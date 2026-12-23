package channelclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"syscall"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/baseclient"
)

// Manager is a client for the operator's channel adapter contract
// (/channel/* on the manager's API port, bearer-token auth). Adapters need no
// Kubernetes access — channel config, cursor state, and status conditions all
// go through this API.
type Manager struct {
	BaseURL string
	Token   string
	HTTP    *http.Client
	// TokenFunc, when set, is read on EVERY request instead of Token — for an
	// identity the process discovers only after it starts (the console's
	// command credential), never a static env var fixed at process start.
	TokenFunc func() string
}

// dialAttempts and dialRetryPause bound how long a call waits out a refused
// connection, which is what a Service answers for the moment a rollout swaps
// the pod behind it.
const dialAttempts = 10

var dialRetryPause = 500 * time.Millisecond //nolint:gochecknoglobals // retry policy, tests shrink it to avoid real waits

// NewManager builds a contract client; the timeout leaves room for the 25s
// ops long-poll.
func NewManager(baseURL, token string) *Manager {
	return &Manager{BaseURL: baseURL, Token: token, HTTP: &http.Client{Timeout: 40 * time.Second}}
}

// ContractVersion is the outbound message contract this adapter speaks. The
// manager refuses the ops long-poll without it: version 1 carried rendered
// `text`, and an adapter still reading that field would post empty messages
// forever rather than fail. Bump only alongside the renderer.
//
// IT DOES NOT MOVE FOR THE BLOCK GRAMMAR. No field was added and none changed
// meaning: a body that was markdown is now markdown plus a grammar, read by the
// component that already read the markdown — this one.
//
// Version 3 (conversation-identity): Op's `conversationId` changes meaning
// from the correlation key to the conversation's system identity, and the
// correlation key moves to a new `correlationId` field. This adapter reads
// neither for its own logic, but an adapter still declaring 2 would be handed
// a `conversationId` that quietly means something else, so it must move too.
//
// Version 4 (channel-output-only, design D-f): this adapter posts no
// message, no read mark and no command to the manager any more — the five
// retired write routes, `POST /channel/inbound` foremost — so it now
// conforms to the obligations "3" no longer describes.
const ContractVersion = "4"

// MessageKind names what the manager is saying.
type MessageKind string

const (
	MsgSignal MessageKind = "signal"
	MsgAnswer MessageKind = "answer"
	MsgRelay  MessageKind = "relay"
	MsgNotice MessageKind = "notice"
)

// Message is one SEMANTIC outbound message. The manager composes meaning; this
// adapter composes presentation (see render.go). Prose fields are markdown in
// the contract's subset: **bold**, *italic*, `code`, ```fenced```, [text](url).
type Message struct {
	Kind MessageKind `json:"kind"`
	Body string      `json:"body,omitempty"`

	// signal
	Pipeline string            `json:"pipeline,omitempty"` // may be empty: inferred, blank when ambiguous
	Source   string            `json:"source,omitempty"`
	Title    string            `json:"title,omitempty"`
	Labels   map[string]string `json:"labels,omitempty"`
	InputRef string            `json:"inputRef,omitempty"`

	// relay
	Origin string `json:"origin,omitempty"`
	Sender string `json:"sender,omitempty"`

	// answer
	Status string `json:"status,omitempty"`

	// notice
	Level string `json:"level,omitempty"`

	// any kind
	//
	// Choices are the actions this message OFFERS — structured like Labels, not
	// prose. The manager states which actions are on offer and nothing about how
	// they look; rendering them as controls is this adapter's decision.
	Choices []Choice `json:"choices,omitempty"`
	// ExpectsReply marks a message that asks the reader for something. Telegram
	// can open the reply box for them, which is the whole reason it matters
	// here: its command menu SENDS on tap, so a bare command leaves nowhere to
	// type the task.
	ExpectsReply bool `json:"expectsReply,omitempty"`
	// InReplyTo is Telegram's own message id for the message this one answers,
	// handed back exactly as this adapter supplied it. It is what lets a control
	// offered on somebody's own words carry those words forward.
	InReplyTo string `json:"inReplyTo,omitempty"`
}

// Choice is one offered action.
type Choice struct {
	Label   string `json:"label"`
	Command string `json:"command"`
}

// TopicDescriptor describes the thread to create. THIS adapter names it, within
// Telegram's own 128-character limit — the manager sends facts, not a title it
// already cut to a length it guessed at.
type TopicDescriptor struct {
	Conversation string            `json:"conversation"`
	Pipeline     string            `json:"pipeline,omitempty"`
	Source       string            `json:"source,omitempty"`
	Title        string            `json:"title,omitempty"`
	Labels       map[string]string `json:"labels,omitempty"`
	Kind         string            `json:"kind,omitempty"`
	// PreviousThreadID is set when a closed conversation is reopened: the topic
	// this conversation used before it was archived. Telegram CAN un-archive,
	// so this adapter honours it and the conversation continues where it left
	// off. An adapter whose transport cannot would ignore it and open a fresh
	// entity, which is equally valid — the manager holds no opinion.
	PreviousThreadID string `json:"previousThreadId,omitempty"`
}

// Op mirrors the manager's outbound operation shape.
type Op struct {
	ID           string `json:"id"`
	Channel      string `json:"channel"`
	Conversation string `json:"conversation,omitempty"`
	// ConversationID is the conversation's system identity (conversation-identity),
	// carried beside Conversation, the display name. OPAQUE to this adapter —
	// never parsed, never derived, never minted here. This adapter keys no
	// state on it today; it is read, if at all, only to tell a reused
	// conversation name apart from a stranger's.
	ConversationID string `json:"conversationId,omitempty"`
	// CorrelationID is the conversation's manager-issued correlation id,
	// carried beside ConversationID. OPAQUE to this adapter — never parsed,
	// never derived, never minted here (channel-adapter.md ADA-14). This
	// adapter's own thread mapping stays exactly what it already was: the
	// transport's ThreadID on one side, this id on the other, with nothing
	// else keying it. Absent on an op for a conversation created before the
	// field existed.
	CorrelationID string  `json:"correlationId,omitempty"`
	Kind          string  `json:"kind"` // "ensure-topic" | "send" | "close-topic" | "delete-conversation"
	ThreadID      *string `json:"threadId,omitempty"`

	Topic   *TopicDescriptor `json:"topic,omitempty"`   // ensure-topic
	Message *Message         `json:"message,omitempty"` // send, delete-conversation

	// deliveryTTL is how long the manager gives this op from its acknowledgement:
	// with no done or failed report by then the manager fails it and never sends
	// it again. Not part of the op on the wire; AckOp answers it.
	deliveryTTL time.Duration
}

// RetryBudget is how long this op may spend absorbing transport backpressure:
// the delivery TTL its acknowledgement started, less a margin that still leaves
// room to report the outcome. The adapter retries against its surface until
// then and reports FAILED if it has not delivered (async-command-bus design
// D-17). A manager that stated no TTL gets a conservative default.
func (o *Op) RetryBudget() time.Duration {
	if o.deliveryTTL <= 0 {
		return DefaultRetryBudget
	}
	margin := min(maxReportMargin, o.deliveryTTL/10)
	return o.deliveryTTL - margin
}

// maxReportMargin is the most of the delivery TTL held back for the report.
const maxReportMargin = 15 * time.Second

// SetDeliveryTTL records the delivery TTL the manager's acknowledgement
// started, so RetryBudget can pace the adapter's retries against it.
func (o *Op) SetDeliveryTTL(d time.Duration) { o.deliveryTTL = d }

// ChannelInfo is one channel served by this adapter, with its opaque config.
// CredentialEnvPrefix (set when the Channel declares credentialsSecretRef)
// locates the channel's projected credentials in this process's environment:
// Secret key K is available as env <prefix>K.
type ChannelInfo struct {
	Name                string          `json:"name"`
	Config              json.RawMessage `json:"config,omitempty"`
	CredentialEnvPrefix string          `json:"credentialEnvPrefix,omitempty"`
}

// Do makes a contract call and decodes the reply, returning the status code.
func (m *Manager) Do(ctx context.Context, method, path string, in, out any) (int, error) {
	code, _, err := m.DoH(ctx, method, path, in, out)
	return code, err
}

// DoH is Do, plus the response headers — the vocabulary revision rides one, so
// a caller that tracks it needs to see them.
func (m *Manager) DoH(ctx context.Context, method, path string, in, out any) (int, http.Header, error) {
	var payload []byte
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return 0, nil, fmt.Errorf("encode %s %s body: %w", method, path, err)
		}
		payload = b
	}
	resp, err := m.Send(ctx, method, path, payload)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	if baseclient.IsRefused(resp.StatusCode) {
		return resp.StatusCode, resp.Header, baseclient.StatusError(method, path, resp.StatusCode, resp.Body)
	}
	if out != nil && resp.StatusCode != http.StatusNoContent {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			return resp.StatusCode, resp.Header, fmt.Errorf("decode %s %s: %w", method, path, err)
		}
	}
	return resp.StatusCode, resp.Header, nil
}

// Send makes the request, waiting out a refused connection. A Service refuses
// for a moment while a rollout swaps the pod behind it, and a refusal means
// nothing reached any server, so repeating the request cannot act twice. Any
// other failure may have come after the request was written and is returned at
// once.
func (m *Manager) Send(ctx context.Context, method, path string, payload []byte) (*http.Response, error) {
	var lastErr error
	for attempt := 0; attempt < dialAttempts; attempt++ {
		if attempt > 0 && !pauseBeforeRedial(ctx) {
			return nil, lastErr
		}
		req, err := baseclient.NewJSONRequest(ctx, method, m.BaseURL+path, payload, m.bearer())
		if err != nil {
			return nil, fmt.Errorf("build %s %s request: %w", method, path, err)
		}
		resp, err := m.HTTP.Do(req)
		if err == nil {
			return resp, nil
		}
		if !errors.Is(err, syscall.ECONNREFUSED) {
			return nil, fmt.Errorf("do %s %s: %w", method, path, err)
		}
		lastErr = err
	}
	return nil, lastErr
}

// bearer is the token for one request: TokenFunc when set, else Token.
func (m *Manager) bearer() string {
	if m.TokenFunc != nil {
		return m.TokenFunc()
	}
	return m.Token
}

// pauseBeforeRedial waits dialRetryPause, reporting false if ctx ended first.
func pauseBeforeRedial(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(dialRetryPause):
		return true
	}
}

// VocabularyRevisionHeader carries the manager's current vocabulary revision on
// every outbound long-poll response — the 200 that delivers an op and the 204
// that delivers none.
//
// It is how a change reaches this adapter while it is otherwise idle. The
// manager cannot dial us: a ChannelAdapter port is optional and the contract is
// pull-only, so the news rides the connection we are already blocked in.
const VocabularyRevisionHeader = "X-Agentops-Vocabulary-Revision"

// NextOp long-polls for the next outbound op; nil when none arrived in time. It
// only READS: the op stays the manager's, and is offered again, until AckOp
// hands it over.
// The second return is the vocabulary revision the manager reported, empty from
// a manager that predates it.
func (m *Manager) NextOp(ctx context.Context, channelType string, waitSeconds int) (*Op, string, error) {
	var op Op
	code, hdr, err := m.DoH(ctx, "GET",
		fmt.Sprintf("/channel/ops?adapter=%s&contract=%s&wait=%d",
			url.QueryEscape(channelType), ContractVersion, waitSeconds), nil, &op)
	rev := hdr.Get(VocabularyRevisionHeader)
	// durable-chat-ops-broker: 503 means the replica that answered is not the
	// current leader and cannot safely claim an op on this adapter's behalf —
	// never a failure to surface or back off from, and distinguished from an
	// ordinary 204 ONLY so the caller can retry at once rather than pacing
	// itself as it would after a genuine error.
	//
	// "Retry at once" only reaches a different replica if the retry actually
	// dials one: a Kubernetes Service picks a backend per TCP CONNECTION, not
	// per request, so an HTTP/1.1 keep-alive connection that happened to land
	// on a non-leader stays pinned to it — every subsequent poll on that same
	// connection gets the same non-leader's 503, forever, with no error ever
	// surfacing (see platform/console's identical fix, where this was
	// measured live). Closing the idle connection here is what makes the NEXT
	// poll dial fresh and gives it a new chance to land on the leader.
	if code == http.StatusServiceUnavailable {
		m.HTTP.CloseIdleConnections()
		return nil, rev, nil
	}
	if err != nil {
		return nil, rev, err
	}
	if code == 204 {
		return nil, rev, nil
	}
	return &op, rev, nil
}

// Vocabulary fetches what may be typed on a chat surface.
//
// This adapter holds NO Kubernetes access — it cannot read a Pipeline and never
// will — so the manager is the only thing that can tell it what is addressable.
// What comes back is UNFILTERED: deciding which of it Telegram can express is
// this adapter's job, not the manager's.
func (m *Manager) Vocabulary(ctx context.Context) (Vocabulary, error) {
	var v Vocabulary
	_, err := m.Do(ctx, "GET", "/channel/vocabulary", nil, &v)
	return v, err
}

// Vocabulary is the manager's list of what a person may type, plus the revision
// identifying it.
type Vocabulary struct {
	Revision string            `json:"revision"`
	Entries  []VocabularyEntry `json:"entries"`
}

// VocabularyEntry is one thing a person may type. Position is `general` (the
// surface a conversation starts from) or `thread` (inside one); Telegram's
// finest command scope is a CHAT, which spans both, so this adapter registers
// the union and the manager's own usage replies correct a command used in the
// wrong place.
type VocabularyEntry struct {
	Kind        string `json:"kind"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Position    string `json:"position"`
	// Icon is how the entry is recognised in a list. Telegram command NAMES
	// take only [a-z0-9_], so it cannot go there — it leads the description,
	// which is the one part of a menu row that accepts an emoji.
	Icon    string `json:"icon,omitempty"`
	Profile string `json:"profile,omitempty"`
}

// ErrOpNotOffered is an acknowledgement the manager refused because the op is
// gone (consumed, failed by its TTL) or is held back behind an earlier op of its
// conversation: nothing to deliver now, and nothing to report.
var ErrOpNotOffered = errors.New("op is not offered")

// AckOp acknowledges an op: the hand-over. From it the manager never sends the op
// again, and the delivery TTL it answers starts. The caller then delivers and
// reports with CompleteOp. Idempotent on the manager's side.
func (m *Manager) AckOp(ctx context.Context, channelType, opID string) (time.Duration, error) {
	var reply struct {
		TTLSeconds int `json:"deliveryTtlSeconds"`
	}
	code, err := m.Do(ctx, "POST",
		fmt.Sprintf("/channel/ops/%s/ack?adapter=%s", url.PathEscape(opID), url.QueryEscape(channelType)), nil, &reply)
	if code == http.StatusNotFound || code == http.StatusConflict {
		return 0, ErrOpNotOffered
	}
	if err != nil {
		return 0, err
	}
	return time.Duration(reply.TTLSeconds) * time.Second, nil
}

// CompleteOp reports an acknowledged op's outcome: done (threadID for
// ensure-topic) or, with opErr, failed. A failure is final on the manager's side.
func (m *Manager) CompleteOp(ctx context.Context, opID, threadID, opErr string) error {
	body := map[string]string{}
	if threadID != "" {
		body["threadId"] = threadID
	}
	if opErr != "" {
		body["error"] = opErr
	}
	_, err := m.Do(ctx, "POST", "/channel/ops/"+url.PathEscape(opID)+"/done", body, nil)
	return err
}

// There is no Inbound method any more (design D-h, channel-output-only):
// POST /channel/inbound is a retired route, and this adapter has no update
// to push into it in the first place — the router forwards every one to
// signals/telegram now. This adapter posts no message, no read mark and no
// command to the manager; it holds the channel-adapter token for the ops
// contract alone, never a signal identity.

// Channels lists the channels of this adapter's type.
func (m *Manager) Channels(ctx context.Context, channelType string) ([]ChannelInfo, error) {
	var out []ChannelInfo
	_, err := m.Do(ctx, "GET", "/channel/channels?adapter="+url.QueryEscape(channelType), nil, &out)
	return out, err
}

// GetState reads adapter cursor state (persisted by the manager as a Channel
// annotation — survives adapter restarts without any adapter-side storage).
func (m *Manager) GetState(ctx context.Context, channel, key string) (string, error) {
	var out struct {
		Value string `json:"value"`
	}
	_, err := m.Do(ctx, "GET", "/channel/state/"+url.PathEscape(channel)+"/"+url.PathEscape(key), nil, &out)
	return out.Value, err
}

// PutState writes adapter cursor state.
func (m *Manager) PutState(ctx context.Context, channel, key, value string) error {
	_, err := m.Do(ctx, "PUT", "/channel/state/"+url.PathEscape(channel)+"/"+url.PathEscape(key),
		map[string]string{"value": value}, nil)
	return err
}

// ReportStatus sets the channel's Ready condition.
func (m *Manager) ReportStatus(ctx context.Context, channel string, ready bool, reason, message string) error {
	_, err := m.Do(ctx, "POST", "/channel/channels/"+url.PathEscape(channel)+"/status",
		map[string]any{"ready": ready, "reason": reason, "message": message}, nil)
	return err
}

// DefaultRetryBudget applies when the manager advertised no delivery TTL — a
// conservative window for absorbing transport backpressure before reporting.
const DefaultRetryBudget = 60 * time.Second
