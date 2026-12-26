// Package coretest holds the fixtures a component's tests share: objects,
// conditions, a cache filled from a list and a manager answering /status. It is
// imported by tests only.
package coretest

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/kernel"
)

// Obj builds an object of the given kind. spec and status are JSON, or empty.
func Obj(kind, name, rv, spec, status string) *kernel.Object {
	o := &kernel.Object{Kind: kind}
	o.Metadata.Name = name
	o.Metadata.ResourceVersion = rv
	o.Metadata.UID = "uid-" + name
	if spec != "" {
		o.Spec = json.RawMessage(spec)
	}
	if status != "" {
		o.Status = json.RawMessage(status)
	}
	return o
}

// Cond renders a status holding one condition.
func Cond(t, status, reason string) string {
	return `{"conditions":[{"type":"` + t + `","status":"` + status + `","reason":"` + reason + `"}]}`
}

type staticSource struct{ objs []*kernel.Object }

func (s staticSource) List(_ context.Context, kind string) ([]*kernel.Object, string, error) {
	var out []*kernel.Object
	for _, o := range s.objs {
		if o.Kind == kind {
			out = append(out, o)
		}
	}
	return out, "1", nil
}

func (s staticSource) Get(_ context.Context, kind, name string) (*kernel.Object, error) {
	for _, o := range s.objs {
		if o.Kind == kind && o.Metadata.Name == name {
			return o, nil
		}
	}
	return nil, errors.New("not found")
}

func (staticSource) Watch(ctx context.Context, _, _ string, _ func(string, *kernel.Object)) error {
	<-ctx.Done()
	return ctx.Err() //nolint:wrapcheck // moved from the root package by console-modular-architecture, which the ratchet reads as new lines
}

// NewCache returns a cache over every kind the console knows, already synced
// with objs. It runs until the test ends.
func NewCache(t *testing.T, objs ...*kernel.Object) *core.Cache {
	t.Helper()
	c := core.NewCache(staticSource{objs: objs}, append(append([]string{}, core.ConfigurableKinds...), core.InstallKinds...))
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go c.Run(ctx)
	if !c.WaitForSync(ctx) {
		t.Fatal("coretest: the cache did not sync")
	}
	return c
}

// StatusManager returns a manager client pointed at a stub serving a fixed
// /status, which exists nowhere else.
func StatusManager(t *testing.T, status *kernel.ManagerStatus) *core.Manager {
	t.Helper()
	return core.NewManager(StatusURL(t, status), Token)
}

// StatusURL starts a stub manager serving a fixed /status and returns its URL, to
// put in Config.ManagerURL.
func StatusURL(t *testing.T, status *kernel.ManagerStatus) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/status" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(status)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// Install is a small but complete namespace: a wired pipeline, a dangling ref, an
// unclaimed source, an unserved channel and a failing pod.
func Install() []*kernel.Object {
	return []*kernel.Object{
		Obj("pipelines", "k8s-ops", "1",
			`{"profileRef":{"name":"k8s-engineer"},"signalSourceRefs":[{"name":"cluster-events"}],`+
				`"channelRefs":[{"name":"console"}],"toolsets":{"mode":"merge","refs":[{"name":"observe"}]}}`,
			Cond("Ready", "True", "")),
		Obj("pipelines", "broken", "1",
			`{"profileRef":{"name":"ghost"},"channelRefs":[{"name":"nowhere"}]}`,
			Cond("Ready", "False", "MissingProfile")),
		Obj("agentprofiles", "k8s-engineer", "1", `{"runtimeRef":{"name":"default"}}`, "{}"),
		Obj("agentruntimes", "default", "1", `{"image":"example/runtime:1"}`, "{}"),
		Obj("mcptoolsets", "observe", "1", `{"tools":["Read","Grep"]}`, "{}"),
		Obj("signalsources", "cluster-events", "1", `{"adapter":"k8s-events"}`,
			`{"conditions":[{"type":"Served","status":"True"},{"type":"Wired","status":"True","reason":"PipelineClaim"}]}`),
		Obj("signalsources", "orphan", "1", `{"adapter":"k8s-events"}`,
			`{"conditions":[{"type":"Served","status":"True"},`+
				`{"type":"Wired","status":"False","reason":"NoPipelineClaim","message":"no Ready Pipeline references this source"}]}`),
		Obj("channels", "console", "1", `{"adapter":"console"}`, Cond("Served", "True", "")),
		Obj("channels", "slack", "1", `{"adapter":"slack"}`,
			`{"conditions":[{"type":"Served","status":"False","reason":"NoServingImplementation"}]}`),
		Obj("channeladapters", "console", "1", `{"image":"example/console:1"}`, Cond("Ready", "True", "")),
		Obj("signaladapters", "k8s-events", "1", `{"image":"example/k8s-events:1"}`, Cond("Ready", "True", "")),
		Obj("deployments", "agentops-manager", "1",
			`{"replicas":1,"template":{"spec":{"containers":[{"name":"manager","image":"example/manager:0.22.0"}]}}}`,
			`{"replicas":1,"readyReplicas":1}`),
		Obj("pods", "agentops-manager-abc-123", "1",
			`{"containers":[{"name":"manager","image":"example/manager:0.22.0"}],"nodeName":"node-1"}`,
			`{"phase":"Running","containerStatuses":[{"name":"manager","ready":true,"restartCount":0,`+
				`"imageID":"docker.io/example/manager@sha256:deadbeef","state":{"running":{}}}]}`),
		Obj("deployments", "agentops-adapter-slack", "1",
			`{"replicas":1,"template":{"spec":{"containers":[{"name":"a","image":"example/slack:1"}]}}}`,
			`{"replicas":1,"readyReplicas":0}`),
		Obj("pods", "agentops-adapter-slack-def-456", "1",
			`{"containers":[{"name":"a","image":"example/slack:1"}]}`,
			`{"phase":"Running","containerStatuses":[{"name":"a","ready":false,"restartCount":7,`+
				`"state":{"waiting":{"reason":"CrashLoopBackOff","message":"back-off"}}}]}`),
	}
}

// Services builds the core over a static source of objs, with the manager
// pointed at managerURL, the way cmd/backend does. It runs the cache until the
// test ends and returns once every kind has synced.
func Services(t *testing.T, cfg *core.Config, objs ...*kernel.Object) *core.Services {
	t.Helper()
	svc := core.NewServices(cfg, staticSource{objs: objs})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go svc.Cache.Run(ctx)
	if !svc.Cache.WaitForSync(ctx) {
		t.Fatal("coretest: the cache did not sync")
	}
	return svc
}

// Token is the browser token Config() configures and Do sends.
const Token = "tok"

// Config is a console configuration with authentication on, writes on and the
// token Do sends.
func Config() *core.Config {
	return &core.Config{
		Namespace: "agent-ops", AdapterName: "console", UIToken: Token,
		AuthEnabled: true, WriteEnabled: true, SignalSourceName: "console",
	}
}

// Do sends one authenticated request to h and records the answer.
func Do(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(context.Background(), method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+Token)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// GetJSON requests path, requires a 200 and decodes the body into into.
func GetJSON(t *testing.T, h http.Handler, path string, into any) *httptest.ResponseRecorder {
	t.Helper()
	rec := Do(h, http.MethodGet, path, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("%s: %d %s", path, rec.Code, rec.Body.String())
	}
	if into != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), into); err != nil {
			t.Fatalf("%s: %v (%s)", path, err, rec.Body.String())
		}
	}
	return rec
}

func jsonUnmarshal(s string, v any) error { return json.Unmarshal([]byte(s), v) } //nolint:wrapcheck // moved from the root package by console-modular-architecture, which the ratchet reads as new lines
