package main

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"
)

// Origination: the console starts a conversation THE WAY EVERYTHING ELSE DOES —
// by emitting a chat signal from a claimed SignalSource.
//
// There is no pipeline-addressed endpoint to use instead — the manager exposes
// none, and this file is why it needs none. Four things follow, and each is the
// reason this is not a thin wrapper around a simpler call:
//
//  1. The invariant holds literally. "Conversations originate only from claimed
//     signal sources" stops being a rule with a side door.
//  2. WHO ANSWERS IS DECLARED, NOT CHOSEN BY THE CALLER. Naming a pipeline in a
//     request body would let the caller pick the agent. A claimed source means
//     the wiring decides, which is the rule's actual point. The console cannot
//     reach an agent no wiring points at.
//  3. Origination becomes visible traffic. A conversation conjured by a direct
//     call materializes from nowhere, leaving a hole in the graph exactly where
//     the operator acted; a console source is a node with an edge, so pressing
//     "start" lights up the graph the console is rendering.
//  4. Self-started conversations join themselves. The claiming pipeline's
//     channel set includes the console Channel, so the conversation arrives with
//     a console thread — no pipeline edit, no copy-paste patch.
//
// The failure mode is diagnosable with machinery that already exists: an
// unclaimed console source sits at Wired=False, which reads exactly as "this
// console cannot start conversations yet".

// Reserved labels a chat signal carries. Without the channel label the reply
// has nowhere to go, and the manager refuses the signal — so the console never
// posts one without it.
const (
	labelChatChannel = "agentops.dev/channel"
	labelChatSender  = "agentops.dev/sender"
)

// Originator posts chat signals using the console's SIGNAL identity — a second
// token in the same pod, never the channel one. The two surfaces validate
// against different CRD lists, so using the wrong token here fails with 401
// rather than silently working.
type Originator struct {
	mgr    *Manager
	source string
}

// NewOriginator builds the origination client, or nil when the console holds no
// signal identity. A nil Originator is the honest representation of "this
// console cannot start conversations" and the API reports it with that reason.
func NewOriginator(managerURL, signalToken, source string) *Originator {
	if signalToken == "" || source == "" {
		return nil
	}
	return &Originator{mgr: NewManager(managerURL, signalToken), source: source}
}

// Source names the SignalSource this console originates from.
func (o *Originator) Source() string {
	if o == nil {
		return ""
	}
	return o.source
}

// signalResponse is the manager's /signal/inbound answer. `reason` carries the
// drop explanation — the Wired=False text for an unclaimed source — which is
// exactly what the UI must show instead of a generic error.
type signalResponse struct {
	Queued        int    `json:"queued"`
	Conversations int    `json:"conversations"`
	Reason        string `json:"reason,omitempty"`
}

// FreshInitiationID mints a new, unique initiationId for a brand-new task: the
// request is its own aggregation unit, by construction — the contract's
// "minted" case. A continuation into a conversation the console already
// displays is the "propagated" case instead: the caller passes that
// conversation's own correlationId to Start verbatim, never one of these.
func FreshInitiationID() string {
	return "console-" + strconv.FormatInt(time.Now().UnixNano(), 36)
}

// FreshSignalID mints a per-MESSAGE id, distinct from the conversation-wide
// correlationId a reply's initiationId carries: signal-adapter-contract's
// `signalId` names one message, stable across a re-send of it, never the
// many messages one conversation shares.
func FreshSignalID() string {
	return "console-reply-" + strconv.FormatInt(time.Now().UnixNano(), 36)
}

// Start emits one chat signal carrying initiationID verbatim — minted fresh
// by the caller for a new task, or a conversation's own stamped correlationId
// for a continuation. Start never mints or derives one itself: which case
// applies is the caller's decision, not something to infer from the
// arguments. It returns the manager's drop reason when the source is not
// claimed, rather than an error: nothing failed — the system is telling the
// operator what is missing.
func (o *Originator) Start(ctx context.Context, channel, sender, reader, task, initiationID string) (reason string, err error) {
	if o == nil {
		return "", fmt.Errorf("this console holds no signal identity: declare a SignalAdapter with " +
			"servedBy pointing at this ChannelAdapter, and set SIGNAL_SOURCE_NAME")
	}
	if channel == "" {
		return "", fmt.Errorf("no console Channel is served, so a reply would have nowhere to go")
	}
	var out signalResponse
	_, err = o.mgr.Do(ctx, "POST", "/signal/inbound", map[string]any{
		"source": o.source,
		kindSignals: []map[string]any{{
			"initiationId": initiationID,
			"kind":         "chat",
			"payload":      task,
			// Opaque, and only so the manager can mark it read for the person
			// who asked. Empty when this console has no salt projected.
			"reader": reader,
			"labels": map[string]string{
				labelChatChannel: channel,
				labelChatSender:  sender,
			},
		}},
	}, &out)
	if err != nil {
		return "", err
	}
	return out.Reason, nil
}

// ReplyRequest is what Reply needs to route a person's typed message to an
// already-open conversation — a data clump of six strings, named once here
// rather than repeated at every call site and flagged by the parameter-count
// linter at the one that mattered least (revive's argument-limit).
type ReplyRequest struct {
	// Channel is the console Channel the reply travels through.
	Channel string
	// CorrelationID is the conversation's own correlationId, carried as
	// initiationId exactly as a fresh origination's does (ADP-2: the same id,
	// propagated rather than minted).
	CorrelationID string
	// ConversationID is the conversation's system identity (conversationId),
	// so the manager addresses THAT conversation rather than opening another
	// one under the same correlationId.
	ConversationID string
	Sender         string
	// Reader is the opaque per-person key, empty when no salt is projected.
	Reader string
	Text   string
}

// Reply posts a person's typed message to an EXISTING conversation as a
// chat signal addressed by id (design D-g/D-i of channel-output-only) —
// the console's one other write, both through this same signal identity
// now that /channel/inbound is retired.
//
// The manager decides the rest asynchronously (resolveReply's four ordered
// checks — unknown, correlation mismatch, closed, channel not bound) and
// answers 202 either way; a reply drop reason is not in this response; the
// only error this returns is "nothing was posted".
func (o *Originator) Reply(ctx context.Context, req ReplyRequest) error {
	if o == nil {
		return errors.New("this console holds no signal identity: declare a SignalAdapter with " +
			"servedBy pointing at this ChannelAdapter, and set SIGNAL_SOURCE_NAME")
	}
	if req.Channel == "" {
		return errors.New("no console Channel is served, so a reply would have nowhere to go")
	}
	if req.CorrelationID == "" || req.ConversationID == "" {
		return errors.New("this conversation predates correlation ids, so a reply cannot be routed to it")
	}
	_, err := o.mgr.Do(ctx, "POST", "/signal/inbound", map[string]any{
		"source": o.source,
		kindSignals: []map[string]any{{
			"initiationId":   req.CorrelationID,
			"conversationId": req.ConversationID,
			"signalId":       FreshSignalID(),
			"kind":           "chat",
			"payload":        req.Text,
			"reader":         req.Reader,
			"labels": map[string]string{
				labelChatChannel: req.Channel,
				labelChatSender:  req.Sender,
			},
		}},
	}, nil)
	return err
}
