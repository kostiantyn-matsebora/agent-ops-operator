package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Manager is a client for the operator's signal adapter contract (/signal/*
// on the manager's API port, bearer-token auth). Adapters need no Kubernetes
// access — source config and status conditions go through this API;
// normalized signals go in through /signal/inbound, and everything past
// normalization is the manager's.
type Manager struct {
	BaseURL string
	Token   string
	HTTP    *http.Client

	mu sync.Mutex
	// contractSeen is the X-Agentops-Signal-Contract value from the most
	// recent /signal/* response, set on every call do makes regardless of
	// which endpoint or whether it succeeded (signalAuth sets the header
	// first, ahead of any auth or validation outcome). Empty until the first
	// response arrives — a manager that predates the header looks identical
	// to one this adapter has not spoken to yet, and both must hold back a
	// reply for the same reason (design D-f, channel-output-only).
	contractSeen string
}

// NewManager builds a contract client.
func NewManager(baseURL, token string) *Manager {
	return &Manager{BaseURL: baseURL, Token: token, HTTP: &http.Client{Timeout: 30 * time.Second}}
}

// SignalContractHeader is the header the manager sets on every /signal/*
// response, naming the signal-adapter-contract version it speaks.
const SignalContractHeader = "X-Agentops-Signal-Contract"

// MinReplyContract is the lowest contract version that understands a reply's
// conversationId field. Sending one to a manager older than this silently
// opens a new conversation instead of joining the existing one (design D-f).
const MinReplyContract = "2.7.0"

// recordContract remembers the contract version a response carried. A blank
// value (no header at all) is left unrecorded rather than overwriting a
// version this adapter already saw — the version only ever gets fresher.
func (m *Manager) recordContract(v string) {
	if v == "" {
		return
	}
	m.mu.Lock()
	m.contractSeen = v
	m.mu.Unlock()
}

// ReadyForReplies reports whether this adapter has seen, on any prior
// /signal/* response, a contract version at or past MinReplyContract. The
// registry loop's own periodic Sources() poll is enough to learn this well
// before any reply ever needs to send one — there is no dedicated version
// probe, per signal-adapter-contract's rejection of probing GET
// /signal/threads for exactly this purpose.
func (m *Manager) ReadyForReplies() bool {
	m.mu.Lock()
	seen := m.contractSeen
	m.mu.Unlock()
	return versionAtLeast(seen, MinReplyContract)
}

// versionAtLeast compares two dot-separated numeric versions. An empty or
// unparseable segment reads as 0, so "2.7" is at least "2.7.0" and a blank
// have is never at least anything.
func versionAtLeast(have, want string) bool {
	if have == "" {
		return false
	}
	haveParts := strings.Split(have, ".")
	wantParts := strings.Split(want, ".")
	for i := 0; i < len(wantParts); i++ {
		var h, w int
		if i < len(haveParts) {
			h, _ = strconv.Atoi(haveParts[i])
		}
		w, _ = strconv.Atoi(wantParts[i])
		if h != w {
			return h > w
		}
	}
	return true
}

// SourceInfo is one signal source served by this adapter.
type SourceInfo struct {
	Name                string          `json:"name"`
	Config              json.RawMessage `json:"config,omitempty"`
	CredentialEnvPrefix string          `json:"credentialEnvPrefix,omitempty"`
}

// Signal is the contract's normalized signal shape.
type Signal struct {
	InitiationID string `json:"initiationId"`
	SignalID     string `json:"signalId,omitempty"` // this one message, stable across re-sends
	// ConversationID addresses an existing conversation by its system
	// identity (design D-i, channel-output-only) — set on a reply only,
	// never on a new request. Absent/omitted routes exactly as a signal
	// with no field at all always has.
	ConversationID string            `json:"conversationId,omitempty"`
	Labels         map[string]string `json:"labels,omitempty"`
	Title          string            `json:"title,omitempty"`
	Payload        string            `json:"payload,omitempty"`
	Kind           string            `json:"kind,omitempty"`
}

// InboundResult is the manager's routing outcome for a signal batch.
type InboundResult struct {
	Queued int    `json:"queued"`
	Reason string `json:"reason,omitempty"`
}

func (m *Manager) do(ctx context.Context, method, path string, in, out any) error {
	_, err := m.doStatus(ctx, method, path, in, out)
	return err
}

// doStatus is do, plus the HTTP status code: LookupThread needs to tell its
// own 404 and 409 apart from a transport error, which the generic >=400
// wrapping below would otherwise collapse into one indistinguishable error.
// Every call through here also records the signal contract header
// (recordContract) — the one way this adapter learns the manager's version
// while otherwise idle, since the manager cannot dial it.
func (m *Manager) doStatus(ctx context.Context, method, path string, in, out any) (int, error) {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return 0, fmt.Errorf("marshal %s %s: %w", method, path, err)
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, m.BaseURL+path, body)
	if err != nil {
		return 0, fmt.Errorf("build request %s %s: %w", method, path, err)
	}
	req.Header.Set("Authorization", "Bearer "+m.Token)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := m.HTTP.Do(req)
	if err != nil {
		return 0, fmt.Errorf("do %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	m.recordContract(resp.Header.Get(SignalContractHeader))
	if resp.StatusCode >= 400 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return resp.StatusCode, fmt.Errorf("%s %s: %d %s", method, path, resp.StatusCode, bytes.TrimSpace(b))
	}
	if out != nil && resp.StatusCode != 204 {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			return resp.StatusCode, fmt.Errorf("decode %s %s: %w", method, path, err)
		}
	}
	return resp.StatusCode, nil
}

// Sources lists the signal sources of this adapter's type.
func (m *Manager) Sources(ctx context.Context, sourceType string) ([]SourceInfo, error) {
	var out []SourceInfo
	err := m.do(ctx, "GET", "/signal/sources?adapter="+url.QueryEscape(sourceType), nil, &out)
	return out, err
}

// Inbound pushes normalized signals for a source and returns the manager's
// routing outcome.
func (m *Manager) Inbound(ctx context.Context, source string, signals []Signal) (InboundResult, error) {
	var out InboundResult
	err := m.do(ctx, "POST", "/signal/inbound", map[string]any{
		"source": source, "signals": signals,
	}, &out)
	return out, err
}

// ThreadResult is GET /signal/threads' answer: the two ids a reply needs and
// nothing else (signal-adapter-contract).
type ThreadResult struct {
	ConversationID string `json:"conversationId"`
	CorrelationID  string `json:"correlationId"`
}

// errThreadUnknown covers both of the lookup's negative answers the contract
// requires reading alike: 404 (no such thread) and 409 (a thread whose
// conversation predates correlation ids, so it cannot carry a reply either).
// Neither is distinguishable from the other by design, and neither leaves
// anything for this adapter to post.
var errThreadUnknown = errors.New("thread unknown or has no correlation id")

// LookupThread resolves a channel + transport thread id to the conversation
// a reply there addresses (design D-d/D-i). It is the one manager call a
// reply-carrying signal adapter needs before it can construct one — this
// process is not channel-telegram and shares no in-memory mapping with it.
func (m *Manager) LookupThread(ctx context.Context, channel, threadID string) (ThreadResult, error) {
	var out ThreadResult
	code, err := m.doStatus(ctx, "GET",
		"/signal/threads?channel="+url.QueryEscape(channel)+"&threadId="+url.QueryEscape(threadID),
		nil, &out)
	if code == http.StatusNotFound || code == http.StatusConflict {
		return ThreadResult{}, errThreadUnknown
	}
	if err != nil {
		return ThreadResult{}, err
	}
	return out, nil
}

// ReportStatus sets the source's Ready condition.
func (m *Manager) ReportStatus(ctx context.Context, source string, ready bool, reason, message string) error {
	return m.do(ctx, "POST", "/signal/sources/"+url.PathEscape(source)+"/status",
		map[string]any{"ready": ready, "reason": reason, "message": message}, nil)
}
