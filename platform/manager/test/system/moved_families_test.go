//go:build system

package system

import (
	"encoding/json"
	"sort"
	"strings"
	"testing"
)

// 13.2 (manager-modulith) — the action-table lane: every family the module
// move relocated (wiring, signals, channels, coordination, runtimes,
// conversations, plus the foundation's own) answers a real cluster with the
// response docs/contracts/actions.md records for it.
//
// The recorded response is that page's "Response today" column: a status and
// a body shape. Only a live manager decides it — behind the real auth
// wrappers, the real leader proxy and the real state store, which the
// in-process action-table test (httpapi) never meets. One representative
// route per family is called, plus one recorded refusal where the table pins
// one. A body is compared by its top-level KEYS (a recorded shape), never by
// values a cluster mints.
type recordedResponse struct {
	family string
	method string
	path   string
	auth   string // a bearer value; "" sends none
	body   string
	status int
	// keys are the top-level object keys the recorded body carries. nil asserts
	// nothing about the body; isArray asserts a JSON array instead.
	keys    []string
	isArray bool
}

func TestMovedCommandFamiliesAnswerAsRecorded(t *testing.T) {
	e := requireEnv(t)
	adapter := bearerPrefix + e.Values.AdapterToken
	command := bearerPrefix + e.Values.CommandToken
	state := bearerPrefix + e.Values.StateReadToken
	missing := "no-such-conversation-families"

	rows := []recordedResponse{
		// foundation
		{family: "foundation", method: "GET", path: "/healthz", status: 200, keys: []string{"ok"}},
		{family: "foundation", method: "GET", path: "/activity", auth: adapter, status: 200, keys: []string{"events", "cursor", "resync"}},
		{family: "foundation", method: "GET", path: "/state/tasks", auth: state, status: 200, keys: []string{"stats"}},
		{family: "foundation", method: "GET", path: "/state/dead-letters", auth: state, status: 200, keys: []string{"items"}},
		{family: "foundation", method: "GET", path: "/status", auth: adapter, status: 200, keys: []string{"version"}},
		// wiring
		{family: "wiring", method: "GET", path: "/pipelines/" + PipelineConsole + "/resolved", auth: adapter, status: 200},
		{family: "wiring", method: "GET", path: "/pipelines/no-such-pipeline/resolved", auth: adapter, status: 404},
		// channels
		{family: "channels", method: "GET", path: "/channel/channels?adapter=" + ChannelConsole, auth: adapter, status: 200, isArray: true},
		{family: "channels", method: "GET", path: "/channel/vocabulary", auth: adapter, status: 200},
		{family: "channels", method: "PUT", path: "/channel/state/" + ChannelConsole + "/families-probe", auth: adapter, body: `{"value":"recorded"}`, status: 200, keys: []string{"ok"}},
		{family: "channels", method: "GET", path: "/channel/state/" + ChannelConsole + "/families-probe", auth: adapter, status: 200, keys: []string{"value"}},
		{family: "channels", method: "POST", path: "/channel/inbound", auth: adapter, body: `{}`, status: 410, keys: []string{"error", "replacement"}},
		{family: "channels", method: "POST", path: "/channel/inbound", status: 401},
		// signals
		{family: "signals", method: "GET", path: "/signal/sources?adapter=e2e", auth: adapter, status: 200, isArray: true},
		{family: "signals", method: "PUT", path: "/signal/state/" + SourceTasks + "/families-probe", auth: adapter, body: `{"value":"recorded"}`, status: 200, keys: []string{"ok"}},
		{family: "signals", method: "GET", path: "/signal/state/" + SourceTasks + "/families-probe", auth: adapter, status: 200, keys: []string{"value"}},
		{family: "signals", method: "GET", path: "/state/signals", auth: state, status: 200, keys: []string{"revision", "items"}},
		{family: "signals", method: "GET", path: "/signal/threads", auth: adapter, status: 400},
		// conversations
		{family: "conversations", method: "GET", path: "/state/conversations", auth: state, status: 200, keys: []string{"revision", "items"}},
		{family: "conversations", method: "GET", path: "/state/conversations/" + missing, auth: state, status: 404},
		{family: "conversations", method: "POST", path: "/command/conversations/" + missing + "/reopen", auth: command, body: `{"actor":"` + commandActor + `"}`, status: 404},
		{family: "conversations", method: "POST", path: "/command/conversations/read", auth: command, body: `{"actor":"` + commandActor + `","reads":[]}`, status: 400},
		// runtimes (the /work claim the runtime pod long-polls)
		{family: "runtimes", method: "GET", path: "/work", status: 400},
		// coordination (the per-conversation token is checked inside the handler)
		{family: "coordination", method: "POST", path: "/coordinate/agents", auth: bearerPrefix + "not-a-derived-token", body: `{}`, status: 401},
		{family: "coordination", method: "POST", path: "/coordinate/open-roots", auth: bearerPrefix + "not-a-derived-token", body: `{"conversation":"x"}`, status: 401},
	}

	for _, r := range rows {
		t.Run(r.family+" "+r.method+" "+strings.SplitN(r.path, "?", 2)[0], func(t *testing.T) {
			code, out := e.do(t, r.method, e.Manager.URL()+r.path, []byte(r.body), r.auth)
			if code != r.status {
				t.Fatalf("%s %s: status %d, recorded %d (body %q)", r.method, r.path, code, r.status, out)
			}
			assertRecordedShape(t, r, out)
		})
	}

	// 202 accept: a real signal answers the recorded accept shape.
	t.Run("signals POST /signal/inbound", func(t *testing.T) {
		res := e.PostTask(t, SourceUnclaimed, "families-recorded-accept", "echo recorded")
		for _, k := range []string{"invocationId", "taskIds", "queued"} {
			if _, ok := res[k]; !ok {
				t.Fatalf("POST /signal/inbound: 202 body lacks %q, recorded {invocationId,taskIds,queued}: %v", k, res)
			}
		}
	})
}

func assertRecordedShape(t *testing.T, r recordedResponse, body string) {
	t.Helper()
	if r.isArray {
		var arr []map[string]any
		if err := json.Unmarshal([]byte(body), &arr); err != nil {
			t.Fatalf("%s %s: body is not a JSON array: %v (%q)", r.method, r.path, err, body)
		}
		return
	}
	if r.keys == nil {
		return
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(body), &obj); err != nil {
		t.Fatalf("%s %s: body is not a JSON object: %v (%q)", r.method, r.path, err, body)
	}
	var got []string
	for k := range obj {
		got = append(got, k)
	}
	sort.Strings(got)
	for _, want := range r.keys {
		if _, ok := obj[want]; !ok {
			t.Fatalf("%s %s: body lacks recorded key %q, has %v", r.method, r.path, want, got)
		}
	}
}
