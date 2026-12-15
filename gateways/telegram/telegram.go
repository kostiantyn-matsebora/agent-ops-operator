package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// Telegram is the minimal Bot API client this process needs: getUpdates, and
// the content-free acknowledgement a selection requires. Sending lives in
// channel-telegram — the router composes and posts no message.
type Telegram struct {
	Token string
	HTTP  *http.Client
	// BaseURL is the Bot API root. Empty means the real one; tests point it at
	// a local server, because a Bot API call with no seam to exercise it is one
	// that ships unverified — which is how a wrong env-var name once ran for a
	// whole implementation pass.
	BaseURL string
}

// telegramAPIBase is the real Bot API root — the DEFAULT. An adapter's
// outbound base URL is configuration, never a constant: TELEGRAM_API_BASE
// points this one poller at a local double, and the single-consumer rule is
// unaffected by where it points.
const telegramAPIBase = "https://api.telegram.org"

// apiBaseEnv is optional, unlike the forwarding targets and the bot token:
// absent takes the default without comment.
const apiBaseEnv = "TELEGRAM_API_BASE"

// resolveAPIBase reads the override from the environment, defaulting to the
// real host; a trailing slash is dropped so the method path joins cleanly.
func resolveAPIBase() string {
	base := strings.TrimSpace(os.Getenv(apiBaseEnv))
	if base == "" {
		return telegramAPIBase
	}
	return strings.TrimRight(base, "/")
}

// NewTelegram builds a client for the configured Bot API root; the HTTP
// timeout leaves room for 20s long-polls.
func NewTelegram(token, base string) *Telegram {
	if base == "" {
		base = telegramAPIBase
	}
	return &Telegram{Token: token, HTTP: &http.Client{Timeout: 35 * time.Second}, BaseURL: strings.TrimRight(base, "/")}
}

type tgResponse struct {
	OK          bool            `json:"ok"`
	Description string          `json:"description"`
	Result      json.RawMessage `json:"result"`
}

const headerContentType = "Content-Type"

// API calls a Bot API method with a JSON body.
func (t *Telegram) API(ctx context.Context, method string, body any) (json.RawMessage, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	base := t.BaseURL
	if base == "" {
		base = telegramAPIBase
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		base+"/bot"+t.Token+"/"+method, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set(headerContentType, "application/json")
	resp, err := t.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var out tgResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	if !out.OK {
		return nil, fmt.Errorf("telegram %s: %s", method, out.Description)
	}
	return out.Result, nil
}

// update is one getUpdates result: the one field the router still acts on,
// plus the VERBATIM JSON. The router forwards Raw untouched — receiving
// adapters parse what they need (chat id, sender, text, thread id, topic
// presence), so the wire shape stays theirs and the router never becomes a
// place Telegram semantics accrue.
//
// There is no topic classification here any more (design D-h,
// channel-output-only): every update goes to signals/telegram regardless of
// is_topic_message, and that adapter is the one that decides, by topic
// presence, whether it is a new request or a reply. The router needs no
// manager round-trip and no CR to make that call, because it no longer makes it.
type update struct {
	UpdateID int64
	// CallbackID is set when this update is a SELECTION on a control. Telegram
	// spins the tapper's client until the bot answers, so the router
	// acknowledges it — see Acknowledge.
	CallbackID string
	Raw        json.RawMessage
}

// parseUpdate reads the one field the router still cares about — the
// callback id, for the unconditional acknowledgement selections get — from an
// update whose Raw JSON the router otherwise forwards untouched.
func parseUpdate(raw json.RawMessage) (update, error) {
	var parsed struct {
		UpdateID      int64 `json:"update_id"`
		CallbackQuery *struct {
			ID string `json:"id"`
		} `json:"callback_query"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return update{}, err
	}
	u := update{UpdateID: parsed.UpdateID, Raw: raw}
	if parsed.CallbackQuery != nil {
		u.CallbackID = parsed.CallbackQuery.ID
	}
	return u, nil
}

// Acknowledge answers a selection so the tapper's client stops waiting.
//
// UNCONDITIONAL AND CONTENT-FREE — it says nothing, decides nothing and reads no
// configuration, which is what keeps it stream hygiene rather than a policy the
// router has no business holding. It lives here because the router is the one
// component that always holds the token: signal-telegram deliberately holds no
// credential, and handing it one to stop a spinner would undo the reason it has
// none.
//
// A failure is logged and dropped by the caller: the selection has already been
// forwarded, and the visible result is the message that follows it.
func (t *Telegram) Acknowledge(ctx context.Context, callbackID string) error {
	_, err := t.API(ctx, "answerCallbackQuery", map[string]any{"callback_query_id": callbackID})
	return err
}

// Call performs an arbitrary Bot API method on channel-telegram's behalf —
// the consolidation that makes this process the SOLE holder of the bot
// token, inbound and outbound alike (see gotchas.md, 2026-10-11:
// chat-ops-broker-telegram-gateway).
//
// Body and contentType are forwarded VERBATIM, and so is the response's
// status and body: a JSON method call and a multipart sendDocument upload
// both pass through unchanged, and the caller's own tgResponse parsing
// (including `parameters.retry_after`) needs nothing new to read. Unlike
// API, this does not retry, inspect `ok`, or unwrap `result` — the caller
// already owns a retry budget keyed off a manager claim this process knows
// nothing about, and retrying here as well would let the two bounds race.
func (t *Telegram) Call(ctx context.Context, method, contentType string, body []byte) (status int, respBody []byte, respContentType string, err error) {
	base := t.BaseURL
	if base == "" {
		base = telegramAPIBase
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		base+"/bot"+t.Token+"/"+method, bytes.NewReader(body))
	if err != nil {
		return 0, nil, "", err
	}
	if contentType != "" {
		req.Header.Set(headerContentType, contentType)
	}
	resp, err := t.HTTP.Do(req)
	if err != nil {
		return 0, nil, "", err
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, nil, "", err
	}
	return resp.StatusCode, out, resp.Header.Get(headerContentType), nil
}

// GetUpdates long-polls for message updates from the given offset, preserving
// each update's raw JSON for verbatim forwarding.
func (t *Telegram) GetUpdates(ctx context.Context, offset int64) ([]update, error) {
	res, err := t.API(ctx, "getUpdates", map[string]any{
		// Selections join messages: a control the manager offered is answered by
		// tapping it, and an update kind we do not ask for is one Telegram never
		// sends.
		"timeout": 20, "offset": offset,
		"allowed_updates": []string{"message", "callback_query"},
	})
	if err != nil {
		return nil, err
	}
	var raws []json.RawMessage
	if err := json.Unmarshal(res, &raws); err != nil {
		return nil, err
	}
	updates := make([]update, 0, len(raws))
	for _, raw := range raws {
		u, err := parseUpdate(raw)
		if err != nil {
			return nil, err
		}
		updates = append(updates, u)
	}
	return updates, nil
}
