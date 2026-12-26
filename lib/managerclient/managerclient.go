// Package managerclient is the signal adapter's client for the operator's
// signal adapter contract (/signal/* on the manager's API port, bearer-token
// auth). Adapters need no Kubernetes access — source config, cursor state and
// status conditions all go through this API. Normalized signals go in through
// /signal/inbound, and everything past normalization is the manager's. The
// client is the same in every signal adapter, so it lives here once.
package managerclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/baseclient"
)

// The contract's wire fields, named in one place.
const (
	fieldSource   = "source"
	fieldSignals  = "signals"
	fieldValue    = "value"
	fieldReady    = "ready"
	fieldReason   = "reason"
	fieldMessage  = "message"
	fieldChannel  = "channel"
	fieldThreadID = "threadId"
	fieldAdapter  = "adapter"
)

// Manager is a client for the signal adapter contract.
type Manager struct {
	BaseURL string
	Token   string
	HTTP    *http.Client

	mu sync.Mutex
	// contractSeen is the X-Agentops-Signal-Contract value from the most
	// recent /signal/* response, set on every call doStatus makes regardless
	// of endpoint or outcome. Empty until the first response arrives — a
	// manager that predates the header looks identical to one this adapter
	// has not spoken to yet, and both must hold back a reply for the same
	// reason (design D-f, channel-output-only).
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
// value is left unrecorded rather than overwriting a version already seen —
// the version only ever gets fresher.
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
// registry loop's periodic Sources() poll learns this well before any reply
// needs to send one — there is no dedicated version probe.
func (m *Manager) ReadyForReplies() bool {
	m.mu.Lock()
	seen := m.contractSeen
	m.mu.Unlock()
	return versionAtLeast(seen, MinReplyContract)
}

// VersionAtLeast reports whether have is at least want, comparing two
// dot-separated numeric versions. It is exported so a contract client that
// wraps another transport (the console's core.Manager) can reuse the same
// gate instead of re-deriving it.
func VersionAtLeast(have, want string) bool { return versionAtLeast(have, want) }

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

// SourceInfo is one signal source served by this adapter, with its opaque
// config. CredentialEnvPrefix (set when the source declares
// credentialsSecretRef) locates projected credentials in this process's
// environment: Secret key K is env <prefix>K.
type SourceInfo struct {
	Name                string          `json:"name"`
	Config              json.RawMessage `json:"config,omitempty"`
	CredentialEnvPrefix string          `json:"credentialEnvPrefix,omitempty"`
}

// Signal is the contract's normalized signal shape. Kind is the lane: "alert"
// (absent), "job", "task" or "chat" — the adapter sets the one it sends.
type Signal struct {
	InitiationID string `json:"initiationId"`
	SignalID     string `json:"signalId,omitempty"`
	// ConversationID addresses an existing conversation by its system
	// identity (design D-i) — set on a reply only, never on a new request.
	ConversationID string            `json:"conversationId,omitempty"`
	Labels         map[string]string `json:"labels,omitempty"`
	Title          string            `json:"title,omitempty"`
	Payload        string            `json:"payload,omitempty"`
	Kind           string            `json:"kind,omitempty"`
	// MatchText carries a log record's text for RULE MATCHING and is never
	// serialized, so it cannot reach the manager by accident. It is not a
	// label: free text with unbounded cardinality would key correlation on
	// exact wording. Adapters that match rules on text set it; others leave it.
	MatchText string `json:"-"`
}

// InboundResult is the manager's routing outcome for a signal batch.
type InboundResult struct {
	Queued int    `json:"queued"`
	Reason string `json:"reason,omitempty"`
}

// ThreadResult is GET /signal/threads' answer: the two ids a reply needs and
// nothing else (signal-adapter-contract).
type ThreadResult struct {
	ConversationID string `json:"conversationId"`
	CorrelationID  string `json:"correlationId"`
}

// ErrThreadUnknown covers both of the lookup's negative answers the contract
// requires reading alike: 404 (no such thread) and 409 (a thread whose
// conversation predates correlation ids). Neither leaves anything to post.
var ErrThreadUnknown = errors.New("thread unknown or has no correlation id")

func (m *Manager) do(ctx context.Context, method, path string, in, out any) error {
	_, err := m.doStatus(ctx, method, path, in, out)
	return err
}

// doStatus is do plus the HTTP status code: LookupThread tells its own 404 and
// 409 apart from a transport error. Every call records the signal contract
// header — the one way an adapter learns the manager's version while idle.
func (m *Manager) doStatus(ctx context.Context, method, path string, in, out any) (int, error) {
	var payload []byte
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return 0, fmt.Errorf("marshal %s %s: %w", method, path, err)
		}
		payload = b
	}
	req, err := baseclient.NewJSONRequest(ctx, method, m.BaseURL+path, payload, m.Token)
	if err != nil {
		return 0, fmt.Errorf("build request %s %s: %w", method, path, err)
	}
	resp, err := m.HTTP.Do(req)
	if err != nil {
		return 0, fmt.Errorf("do %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	m.recordContract(resp.Header.Get(SignalContractHeader))
	if baseclient.IsRefused(resp.StatusCode) {
		return resp.StatusCode, baseclient.StatusError(method, path, resp.StatusCode, resp.Body)
	}
	if out != nil && resp.StatusCode != http.StatusNoContent {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			return resp.StatusCode, fmt.Errorf("decode %s %s: %w", method, path, err)
		}
	}
	return resp.StatusCode, nil
}

// Sources lists the signal sources of this adapter's type.
func (m *Manager) Sources(ctx context.Context, sourceType string) ([]SourceInfo, error) {
	var out []SourceInfo
	err := m.do(ctx, http.MethodGet, "/signal/sources?"+fieldAdapter+"="+url.QueryEscape(sourceType), nil, &out)
	return out, err
}

// Inbound pushes normalized signals for a source and returns the manager's
// routing outcome.
func (m *Manager) Inbound(ctx context.Context, source string, signals []Signal) (InboundResult, error) {
	var out InboundResult
	err := m.do(ctx, http.MethodPost, "/signal/inbound", map[string]any{
		fieldSource: source, fieldSignals: signals,
	}, &out)
	return out, err
}

// GetState reads adapter cursor state (persisted by the manager, survives
// adapter restarts without any adapter-side storage).
func (m *Manager) GetState(ctx context.Context, source, key string) (string, error) {
	var out struct {
		Value string `json:"value"`
	}
	err := m.do(ctx, http.MethodGet, "/signal/state/"+url.PathEscape(source)+"/"+url.PathEscape(key), nil, &out)
	return out.Value, err
}

// PutState writes adapter cursor state.
func (m *Manager) PutState(ctx context.Context, source, key, value string) error {
	return m.do(ctx, http.MethodPut, "/signal/state/"+url.PathEscape(source)+"/"+url.PathEscape(key),
		map[string]string{fieldValue: value}, nil)
}

// LookupThread resolves a channel + transport thread id to the conversation a
// reply there addresses (design D-d/D-i).
func (m *Manager) LookupThread(ctx context.Context, channel, threadID string) (ThreadResult, error) {
	var out ThreadResult
	code, err := m.doStatus(ctx, http.MethodGet,
		"/signal/threads?"+fieldChannel+"="+url.QueryEscape(channel)+"&"+fieldThreadID+"="+url.QueryEscape(threadID),
		nil, &out)
	if code == http.StatusNotFound || code == http.StatusConflict {
		return ThreadResult{}, ErrThreadUnknown
	}
	if err != nil {
		return ThreadResult{}, err
	}
	return out, nil
}

// ReportStatus sets the source's Ready condition.
func (m *Manager) ReportStatus(ctx context.Context, source string, ready bool, reason, message string) error {
	return m.do(ctx, http.MethodPost, "/signal/sources/"+url.PathEscape(source)+"/status",
		map[string]any{fieldReady: ready, fieldReason: reason, fieldMessage: message}, nil)
}
