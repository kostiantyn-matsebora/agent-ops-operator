// Package source is the console channel adapter's client for its upstream, the
// manager's channel contract: the op stream, the acknowledgement and the
// served-channel listing.
//
// The stream only reads. Each op is acknowledged with a plain call, which is the
// adapter's receipt of it: the manager consumes the message there and never
// sends it again. A message pushed and not acknowledged (the adapter died, the
// connection dropped) is offered again on the next connection, so a reconnect
// needs no cursor.
package source

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sync/atomic"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/channelclient"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/channel/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core"
)

// ContractVersion is the outbound message contract this adapter speaks. The
// manager refuses the ops stream without it: an adapter reading a retired field
// would render empty entries and look healthy doing it.
//
// Version 3 (conversation-identity): the op's `conversationId` means the
// conversation's system identity and the correlation key moved to
// `correlationId`. This adapter reads neither, but it must move with the manager.
const ContractVersion = "3"

// SSE event names on the op stream.
const (
	eventOp         = "op"
	eventVocabulary = "vocabulary"
)

// StreamIdleTimeout is how long the op stream may go without a byte before it
// is treated as dead: a half-open connection no FIN will ever announce. The
// manager's keep-alive arrives every 20s, so this spans three missed ones.
var StreamIdleTimeout = 60 * time.Second //nolint:gochecknoglobals // tests shorten it

// ChannelInfo is one channel served by this adapter, with its opaque config.
type ChannelInfo = channelclient.ChannelInfo

// Manager is the adapter's client for the manager's channel contract.
type Manager struct {
	mgr *core.Manager
}

// NewManager builds the client over a core manager client authenticated as the
// channel identity.
func NewManager(mgr *core.Manager) *Manager { return &Manager{mgr: mgr} }

// StreamOps opens the stream and calls handle for every `op` event, in order,
// until the connection ends. onVocabulary receives the revision the response
// header and every `vocabulary` event carry.
//
// It returns handle's own error when handle fails (the connection is dropped and
// the reconnect is offered whatever was not acknowledged), core.ErrStreamIdle
// when the connection went silent, and nil on a clean end of stream.
func (m *Manager) StreamOps(ctx context.Context, adapter string, onVocabulary func(revision string), handle func(op *contract.Op) error) error {
	path := fmt.Sprintf("/channel/ops/stream?adapter=%s&contract=%s", url.QueryEscape(adapter), ContractVersion)
	streamCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	req, err := m.mgr.NewSSERequest(streamCtx, path)
	if err != nil {
		return err
	}
	// The ordinary client's Timeout bounds the WHOLE exchange, body included, and
	// would cut a stream built to stay open. Liveness is the idle watchdog's.
	stream := *m.mgr.HTTP
	stream.Timeout = 0
	resp, err := stream.Do(req)
	if err != nil {
		return fmt.Errorf("open op stream %s: %w", path, err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusServiceUnavailable:
		m.mgr.HTTP.CloseIdleConnections()
		return fmt.Errorf("GET %s: %d", path, resp.StatusCode)
	case resp.StatusCode >= http.StatusBadRequest:
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return fmt.Errorf("GET %s: %d %s", path, resp.StatusCode, bytes.TrimSpace(b))
	}
	if rev := resp.Header.Get(channelclient.VocabularyRevisionHeader); rev != "" && onVocabulary != nil {
		onVocabulary(rev)
	}

	var idled atomic.Bool
	idle := time.AfterFunc(StreamIdleTimeout, func() { idled.Store(true); cancel() })
	defer idle.Stop()
	err = core.ScanSSE(streamCtx, core.NewIdleReader(resp.Body, idle, StreamIdleTimeout), func(f core.SSEFrame) error {
		return applyFrame(f, onVocabulary, handle)
	})
	if idled.Load() && ctx.Err() == nil {
		return core.ErrStreamIdle
	}
	return err
}

// applyFrame dispatches one event of the op stream.
func applyFrame(f core.SSEFrame, onVocabulary func(string), handle func(*contract.Op) error) error {
	switch f.Event {
	case eventVocabulary:
		var v struct {
			Revision string `json:"revision"`
		}
		if json.Unmarshal(f.Data, &v) == nil && v.Revision != "" && onVocabulary != nil {
			onVocabulary(v.Revision)
		}
	case eventOp:
		var op contract.Op
		if err := json.Unmarshal(f.Data, &op); err != nil {
			return fmt.Errorf("decode op event %q: %w", f.ID, err)
		}
		if op.ID == "" {
			return fmt.Errorf("op event %q carries no id", f.ID)
		}
		return handle(&op)
	}
	return nil
}

// AckOp acknowledges one op: the adapter's receipt of it. The manager consumes
// the message at this call. A message already gone (404: consumed, or expired out
// of the log) is a harmless duplicate and is not an error.
func (m *Manager) AckOp(ctx context.Context, adapter, id string) error {
	path := fmt.Sprintf("/channel/ops/%s/ack?adapter=%s", url.PathEscape(id), url.QueryEscape(adapter))
	code, err := m.mgr.Do(ctx, http.MethodPost, path, nil, nil)
	if code == http.StatusNotFound {
		return nil
	}
	return err
}

// Channels lists the channels this adapter serves.
func (m *Manager) Channels(ctx context.Context, adapter string) ([]ChannelInfo, error) {
	return m.mgr.Channels(ctx, adapter)
}

// ReportStatus sets a served channel's Ready condition.
func (m *Manager) ReportStatus(ctx context.Context, channel string, ready bool, reason, message string) error {
	return m.mgr.ReportStatus(ctx, channel, ready, reason, message)
}
