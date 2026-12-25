//nolint:staticcheck // the harness speaks the deprecated spec.inputs field on purpose: it is the read surface a test is written against
package integration

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/inputqueue"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// queueingClient is the harness's client for Conversations. The manager keeps
// every input on the conversation's input queue, never on the record, and the
// read surface (/state) shows the waiting ones in spec.inputs. A test is
// written against that view, so this client gives it:
//
//   - a read (Get, List) shows the inputs waiting on the queue in spec.inputs.
//   - a write (Create, Update, Patch) takes the inputs the test declared in
//     spec.inputs onto the queue, and writes the conversation without them.
//
// Inputs a RECORD carries are the migration's concern: its own tests seed the
// record directly through the store, never through this client.
type queueingClient struct {
	client.Client
}

func (c *queueingClient) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if err := c.Client.Get(ctx, key, obj, opts...); err != nil {
		return err
	}
	if conv, ok := obj.(*agentopsv1alpha1.Conversation); ok {
		return showQueued(ctx, conv)
	}
	return nil
}

func (c *queueingClient) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	if err := c.Client.List(ctx, list, opts...); err != nil {
		return err
	}
	if convs, ok := list.(*agentopsv1alpha1.ConversationList); ok {
		for i := range convs.Items {
			if err := showQueued(ctx, &convs.Items[i]); err != nil {
				return err
			}
		}
	}
	return nil
}

func (c *queueingClient) Create(ctx context.Context, obj client.Object, opts ...client.CreateOption) error {
	return c.writeConversation(ctx, obj, func() error { return c.Client.Create(ctx, obj, opts...) })
}

func (c *queueingClient) Update(ctx context.Context, obj client.Object, opts ...client.UpdateOption) error {
	return c.writeConversation(ctx, obj, func() error { return c.Client.Update(ctx, obj, opts...) })
}

func (c *queueingClient) Patch(ctx context.Context, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
	return c.writeConversation(ctx, obj, func() error { return c.Client.Patch(ctx, obj, patch, opts...) })
}

// writeConversation runs a write with the declared inputs taken off the
// conversation, then queues the ones the queue does not already hold.
func (c *queueingClient) writeConversation(ctx context.Context, obj client.Object, write func() error) error {
	conv, ok := obj.(*agentopsv1alpha1.Conversation)
	if !ok || len(conv.Spec.Inputs) == 0 {
		return write()
	}
	declared := conv.Spec.Inputs
	conv.Spec.Inputs = nil
	if err := write(); err != nil {
		conv.Spec.Inputs = declared
		return err
	}
	waiting, err := testInputs.Waiting(ctx, conv.Name)
	if err != nil {
		return fmt.Errorf("read the inputs waiting on %q: %w", conv.Name, err)
	}
	held := map[string]bool{}
	for i := range waiting {
		held[waiting[i].Item.ID] = true
	}
	for i := range declared {
		if held[declared[i].ID] {
			continue
		}
		item := stateInputOf(declared[i])
		// Qualified by the conversation: the declared ids ("i1") repeat from test
		// to test over one shared bus, and a command id is the dedup key.
		if err := testInputs.Submit(ctx, conv.Name, conv.Name+"/"+item.ID, item, nil); err != nil {
			return fmt.Errorf("queue the input %q a test declared on %q: %w", item.ID, conv.Name, err)
		}
	}
	conv.Spec.Inputs = declared
	return nil
}

// showQueued lists the inputs waiting on the conversation's queue in spec.inputs.
func showQueued(ctx context.Context, conv *agentopsv1alpha1.Conversation) error {
	conv.Spec.Inputs = nil
	waiting, err := testInputs.Waiting(ctx, conv.Name)
	if err != nil {
		return fmt.Errorf("read the inputs waiting on %q: %w", conv.Name, err)
	}
	for i := range waiting {
		conv.Spec.Inputs = append(conv.Spec.Inputs, apiInputOf(waiting[i].Item))
	}
	return nil
}

// stateInputOf is the record view of an input a test declared on a Conversation.
func stateInputOf(in agentopsv1alpha1.InputItem) state.InputItem {
	item := state.InputItem{
		ID: in.ID, Type: string(in.Type), Payload: in.Payload, Agent: in.Agent, ReceivedAt: in.ReceivedAt.Time,
	}
	if in.PayloadRef != nil {
		item.PayloadRef = state.Key(in.PayloadRef.Name)
	}
	if o := in.Origin; o != nil {
		item.Origin = &state.InputOrigin{Kind: string(o.Kind), Name: o.Name, Entry: o.Entry, SignalKind: o.SignalKind, Sender: o.Sender}
	}
	return item
}

// apiInputOf is the wire view of a queued input, as /state lists it.
func apiInputOf(in state.InputItem) agentopsv1alpha1.InputItem {
	item := agentopsv1alpha1.InputItem{
		ID: in.ID, Type: agentopsv1alpha1.InputType(in.Type), Payload: in.Payload, Agent: in.Agent,
	}
	if in.PayloadRef != "" {
		item.PayloadRef = &agentopsv1alpha1.ObjectRef{Name: string(in.PayloadRef)}
	}
	if o := in.Origin; o != nil {
		item.Origin = &agentopsv1alpha1.InputOrigin{
			Kind: agentopsv1alpha1.OriginKind(o.Kind), Name: o.Name, Entry: o.Entry, SignalKind: o.SignalKind, Sender: o.Sender,
		}
	}
	return item
}

// settleQueuedInputs runs every input waiting on the conversation to the end:
// claim and settle, the state an answered conversation reaches.
func settleQueuedInputs(t *testing.T, name string) {
	t.Helper()
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		claimed, err := testInputs.Claim(ctx, name, "test")
		cancel()
		if errors.Is(err, inputqueue.ErrNothing) {
			return
		}
		if err != nil {
			t.Fatalf("claim an input of %s: %v", name, err)
		}
		if err := testInputs.Settle(context.Background(), claimed.TaskUID, claimed.ClaimToken); err != nil {
			t.Fatalf("settle an input of %s: %v", name, err)
		}
	}
}
