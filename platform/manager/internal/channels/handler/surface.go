package handler

import (
	"context"
	"strings"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	query "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-query"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/contract"
	wiringcontract "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/wiring/contract"
)

// Surface answers what a signal asks about a chat surface: does a Channel
// exist, how does a chat payload read, and a notice posted on one.
type Surface struct {
	// Reader reads the Channel a chat signal names.
	Reader client.Reader
	// Namespace is the control namespace the Channel lives in.
	Namespace string
	// Ops carries the notices, fire-and-forget. Nil skips them.
	Ops *OpQueue
	// Queries reaches the wiring module's addressing parse.
	Queries *query.Processor
}

// channel reads a Channel by name; nil when it does not exist.
func (s *Surface) channel(ctx context.Context, name string) *agentopsv1alpha1.Channel {
	if name == "" {
		return nil
	}
	var ch agentopsv1alpha1.Channel
	if err := s.Reader.Get(ctx, types.NamespacedName{Namespace: s.Namespace, Name: name}, &ch); err != nil {
		return nil
	}
	return &ch
}

// ChannelExists answers whether a Channel exists.
func (s *Surface) ChannelExists(q contract.ChannelQuery) (contract.ChannelExists, error) {
	return contract.ChannelExists{Exists: s.channel(context.Background(), q.Name) != nil}, nil
}

// ChatText answers how a chat payload parses: the addressing is the wiring
// module's rule, what answers in place is this module's vocabulary.
func (s *Surface) ChatText(q contract.ChatTextQuery) (contract.ChatText, error) {
	got, err := query.Execute[wiringcontract.ParseAddressing, wiringcontract.Addressing](s.Queries,
		wiringcontract.ParseAddressing{Text: strings.TrimSpace(q.Text)})
	if err != nil {
		return contract.ChatText{}, err
	}
	if !got.Data.Parsed {
		return contract.ChatText{}, nil
	}
	a := got.Data
	return contract.ChatText{Addressed: true, Target: a.Pipeline, Task: a.Rest, AnswersInPlace: contract.AnswersInPlace(a.Pipeline, a.Rest)}, nil
}

// Notify posts a warning on a Channel, linked to the message that provoked it.
func (s *Surface) Notify(ctx context.Context, n contract.Notify) (contract.Notified, error) {
	if s.Ops == nil {
		return contract.Notified{}, nil
	}
	ch := s.channel(ctx, n.Channel)
	if ch == nil {
		return contract.Notified{}, nil
	}
	msg := contract.Warn(n.Text)
	msg.InReplyTo = n.InReplyTo
	if len(n.Choices) > 0 {
		msg.Choices = make([]contract.Choice, 0, len(n.Choices))
		msg.Choices = append(msg.Choices, n.Choices...)
	}
	s.Ops.EnqueueMessage(ctx, ch, nil, nil, msg)
	return contract.Notified{}, nil
}
