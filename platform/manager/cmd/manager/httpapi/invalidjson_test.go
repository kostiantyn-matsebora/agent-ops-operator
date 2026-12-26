package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	conversationstrigger "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/trigger"

	httptransport "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-http"
	channelscontract "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/contract"
	channelstrigger "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/trigger"
)

// Malformed JSON bodies are refused with the same message across every
// endpoint that reads one -- errInvalidJSON's whole reason for existing.
// Two of its four call sites need no more than a Server zero value: neither
// handler reads anything before the body parse.
func TestMalformedBodyIsRefusedWithoutReadingAnything(t *testing.T) {
	s := &Server{}
	s.ensureCommands()

	for name, call := range map[string]func(http.ResponseWriter, *http.Request){
		"handleWorkDone":      httptransport.Sync(s.Commands, conversationstrigger.DecodeWorkDone, conversationstrigger.EncodeWorkDone),
		"handleChannelOpDone": httptransport.Sync(s.Commands, channelstrigger.DecodeComplete, channelstrigger.EncodeOK[channelscontract.OpCompleted]),
	} {
		t.Run(name, func(t *testing.T) {
			req := httptest.NewRequest("POST", "/work/done", strings.NewReader("{not json"))
			rec := httptest.NewRecorder()
			call(rec, req)
			if rec.Code != 400 {
				t.Fatalf("status = %d, want 400", rec.Code)
			}
			if !strings.Contains(rec.Body.String(), errInvalidJSON) {
				t.Fatalf("body = %q, want it to name the parse failure", rec.Body.String())
			}
		})
	}
}
