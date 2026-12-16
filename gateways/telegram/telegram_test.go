package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestParseUpdate pins the one field this process still reads off an update:
// the callback id a selection carries, for the acknowledgement it gets. There
// is no topic classification here any more (design D-h, channel-output-only)
// — that decision belongs to signal-telegram now.
func TestParseUpdate(t *testing.T) {
	cases := []struct {
		name   string
		raw    string
		wantID int64
	}{
		{
			name:   "general-surface message",
			raw:    `{"update_id":11,"message":{"text":"check the disk","chat":{"id":-100}}}`,
			wantID: 11,
		},
		{
			name:   "topic message",
			raw:    `{"update_id":12,"message":{"text":"and the memory?","chat":{"id":-100},"is_topic_message":true,"message_thread_id":42}}`,
			wantID: 12,
		},
		{
			name:   "update without a message",
			raw:    `{"update_id":14}`,
			wantID: 14,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			u, err := parseUpdate(json.RawMessage(tc.raw))
			if err != nil {
				t.Fatal(err)
			}
			if u.UpdateID != tc.wantID {
				t.Fatalf("UpdateID = %d, want %d", u.UpdateID, tc.wantID)
			}
			if string(u.Raw) != tc.raw {
				t.Fatalf("Raw not preserved verbatim:\n got %s\nwant %s", u.Raw, tc.raw)
			}
		})
	}
}

// TestRouteForwardsEveryUpdateToTheSignalAdapter covers the fan-out end to
// end over real HTTP: every update, topic or not, reaches signal-telegram
// alone and never channel-telegram (design D-h) — and the forwarded body is
// the update VERBATIM, since the receiving adapter parses the Telegram shape
// itself and anything the router re-encodes is a field it could lose.
func TestRouteForwardsEveryUpdateToTheSignalAdapter(t *testing.T) {
	var signalGot, channelGot string
	signalSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/updates" {
			t.Errorf("signal adapter got %s, want /updates", r.URL.Path)
		}
		b, _ := io.ReadAll(r.Body)
		signalGot = string(b)
	}))
	defer signalSrv.Close()
	channelSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		channelGot = string(b)
	}))
	defer channelSrv.Close()

	cfg := config{SignalTarget: signalSrv.URL, ChannelTarget: channelSrv.URL}
	r := &router{cfg: cfg, down: NewDownstream()}

	general := `{"update_id":1,"message":{"text":"hello","chat":{"id":-100}}}`
	u, _ := parseUpdate(json.RawMessage(general))
	r.route(context.Background(), u)
	if signalGot != general {
		t.Fatalf("general-surface update did not reach the signal adapter verbatim: %q", signalGot)
	}
	if channelGot != "" {
		t.Fatalf("general-surface update was pushed to the channel adapter: %q", channelGot)
	}

	signalGot, channelGot = "", ""
	topic := `{"update_id":2,"message":{"text":"more","is_topic_message":true,"message_thread_id":7}}`
	u, _ = parseUpdate(json.RawMessage(topic))
	r.route(context.Background(), u)
	if signalGot != topic {
		t.Fatalf("topic update did not reach the signal adapter verbatim: %q", signalGot)
	}
	if channelGot != "" {
		t.Fatalf("topic update was pushed to the channel adapter: %q", channelGot)
	}
}

// TestOffsetDelegation: the router reads and reports the offset through the
// channel adapter, holding no storage of its own.
func TestOffsetDelegation(t *testing.T) {
	var put string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]string{"value": "500"})
		case http.MethodPut:
			var in map[string]string
			_ = json.NewDecoder(r.Body).Decode(&in)
			put = in["value"]
		}
	}))
	defer srv.Close()

	d := NewDownstream()
	got, err := d.GetOffset(context.Background(), srv.URL)
	if err != nil || got != "500" {
		t.Fatalf("GetOffset = %q, %v; want 500", got, err)
	}
	if err := d.PutOffset(context.Background(), srv.URL, "501"); err != nil {
		t.Fatal(err)
	}
	if put != "501" {
		t.Fatalf("PutOffset sent %q, want 501", put)
	}
}

// ---- selections ----------------------------------------------------------
//
// A tap on a control the manager offered is forwarded exactly like a message,
// whether or not it hangs off a topic — the router makes no distinction
// between the two any more (design D-h), only whether an update carries a
// callback id worth acknowledging.

func TestParseUpdateReadsTheCallbackID(t *testing.T) {
	cases := []struct {
		name   string
		raw    string
		wantCB string
	}{
		{
			name: "selection on the general surface",
			raw: `{"update_id":21,"callback_query":{"id":"cb-1","data":"p:k8s-observe",
				"message":{"message_id":9,"chat":{"id":-100}}}}`,
			wantCB: "cb-1",
		},
		{
			name: "selection inside a topic",
			raw: `{"update_id":22,"callback_query":{"id":"cb-2","data":"p:k8s-observe",
				"message":{"message_id":9,"chat":{"id":-100},"is_topic_message":true}}}`,
			wantCB: "cb-2",
		},
		{
			name:   "selection with no attached message",
			raw:    `{"update_id":23,"callback_query":{"id":"cb-3","data":"p:x"}}`,
			wantCB: "cb-3",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			u, err := parseUpdate(json.RawMessage(c.raw))
			if err != nil {
				t.Fatal(err)
			}
			if u.CallbackID != c.wantCB {
				t.Fatalf("CallbackID = %q, want %q", u.CallbackID, c.wantCB)
			}
		})
	}
}

// A plain message carries no callback id, so nothing is acknowledged for it.
func TestPlainMessageIsNotASelection(t *testing.T) {
	u, err := parseUpdate(json.RawMessage(`{"update_id":24,"message":{"text":"hi"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if u.CallbackID != "" {
		t.Fatalf("plain message reported a callback id %q", u.CallbackID)
	}
}

// Selections are an update KIND, and Telegram sends only the kinds we ask for.
func TestGetUpdatesAsksForSelections(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		_, _ = w.Write([]byte(`{"ok":true,"result":[]}`))
	}))
	defer srv.Close()

	tg := &Telegram{Token: "t", HTTP: srv.Client(), BaseURL: srv.URL}
	if _, err := tg.GetUpdates(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
	allowed, _ := body["allowed_updates"].([]any)
	got := map[string]bool{}
	for _, a := range allowed {
		got[a.(string)] = true
	}
	if !got["message"] || !got["callback_query"] {
		t.Fatalf("allowed_updates = %v, want both message and callback_query", allowed)
	}
}

// The acknowledgement is CONTENT-FREE: it stops the tapper's spinner and says
// nothing. Anything it said would be a message the router composed, which is
// the one thing this process must never do.
func TestAcknowledgeSaysNothing(t *testing.T) {
	var method string
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method = r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
	}))
	defer srv.Close()

	tg := &Telegram{Token: "t", HTTP: srv.Client(), BaseURL: srv.URL}
	if err := tg.Acknowledge(context.Background(), "cb-1"); err != nil {
		t.Fatal(err)
	}
	if method != "/bott/answerCallbackQuery" {
		t.Fatalf("method path = %q", method)
	}
	if body["callback_query_id"] != "cb-1" {
		t.Fatalf("callback id not sent: %v", body)
	}
	for _, k := range []string{"text", "show_alert", "url"} {
		if _, ok := body[k]; ok {
			t.Fatalf("acknowledgement carried %q — it must say nothing: %v", k, body)
		}
	}
}
