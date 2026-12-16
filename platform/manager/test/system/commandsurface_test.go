//go:build system

package system

// commandsurface.go holds this package's own callers of the manager's
// /command/* surface (conversation-commands, channel-output-only design
// D-a/D-b) and of the reply-signal lane (design D-i) — the two replacements
// for the five routes channel-output-only retired. A single-conversation
// command needs no channel, no thread and no `commandBody.conversationId`
// precondition here: every caller below already resolved the conversation
// it names a moment earlier, so a reused name racing it is not a case this
// test harness needs to prove.
import (
	"encoding/json"
	"net/url"
	"testing"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
)

// commandActor is this harness's own attribution (design D-c: "every
// command carries who acted") — opaque to the manager, never parsed.
const commandActor = "system-pack"

// postCommand posts one /command/* verb with the command credential
// (distinct from the adapter/control-plane/state-read tokens — commandAuth
// refuses all three), decoding the shared accept response.
func postCommand(t *testing.T, e *Env, path string, body map[string]any) (int, acceptedWire) {
	t.Helper()
	b, _ := json.Marshal(body)
	code, out := e.do(t, "POST", e.Manager.URL()+path, b, bearerPrefix+e.Values.CommandToken)
	var a acceptedWire
	_ = json.Unmarshal([]byte(out), &a)
	return code, a
}

// postCommandAs posts a /command/* verb with an arbitrary bearer value,
// never e.Values.CommandToken — the negative half of 10.3's credential
// matrix (commandAuth refuses every OTHER credential, and an absent
// Authorization header) needs a raw credential postCommand's own signature
// has no room for; every positive-path caller keeps using
// postCommand/postCommandClose/.../postCommandDelete instead.
func postCommandAs(t *testing.T, e *Env, path, bearer string, body map[string]any) (int, string) {
	t.Helper()
	b, _ := json.Marshal(body)
	return e.do(t, "POST", e.Manager.URL()+path, b, bearer)
}

// postCommandClose is POST /command/conversations/{name}/close — the
// replacement for a typed "/close" posted through the retired
// POST /channel/inbound.
func postCommandClose(t *testing.T, e *Env, name string) (int, acceptedWire) {
	t.Helper()
	return postCommand(t, e, "/command/conversations/"+url.PathEscape(name)+"/close", map[string]any{"actor": commandActor})
}

// postCommandReopen is POST /command/conversations/{name}/reopen — the
// replacement for the retired POST /channel/conversations/{name}/reopen.
func postCommandReopen(t *testing.T, e *Env, name string) (int, acceptedWire) {
	t.Helper()
	return postCommand(t, e, "/command/conversations/"+url.PathEscape(name)+"/reopen", map[string]any{"actor": commandActor})
}

// postCommandDelete is POST /command/conversations/{name}/delete — the
// replacement for the retired POST /channel/conversations/{name}/delete.
func postCommandDelete(t *testing.T, e *Env, name string) (int, acceptedWire) {
	t.Helper()
	return postCommand(t, e, "/command/conversations/"+url.PathEscape(name)+"/delete", map[string]any{"actor": commandActor})
}

// postReplySignal posts an addressed chat-signal reply through source and
// channel (design D-i): conv's own ID in conversationId, its correlationId
// as the initiationId, and the required agentops.dev/channel label — the
// replacement for a plain conversation continuation that used to travel as
// arbitrary text on the retired POST /channel/inbound. Never used for a
// typed /close or /exit — those are commands, see postCommandClose/Reopen —
// matching design D-j's own "no surface needs command knowledge" only in
// the sense that a REAL adapter sends the same text either way; this
// harness keeps the two apart because section 9/11's own task-stream
// observations need the one that still lands on the "conv" queue.
func postReplySignal(t *testing.T, e *Env, source string, conv *agentopsv1alpha1.Conversation, channel, text, sender string) (int, acceptedWire) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"source": source, "signals": []any{map[string]any{
		"initiationId":   conv.Spec.CorrelationID,
		"conversationId": string(conv.UID),
		"kind":           "chat",
		"payload":        text,
		"labels":         map[string]string{"agentops.dev/channel": channel, "agentops.dev/sender": sender},
	}}})
	code, out := e.do(t, "POST", e.Manager.URL()+"/signal/inbound", body, bearerPrefix+e.Values.AdapterToken)
	var a acceptedWire
	_ = json.Unmarshal([]byte(out), &a)
	return code, a
}
