package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	channelscontract "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/contract"

	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	httptransport "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-http"
	query "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-query"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/adapterkit"
)

type ChannelListQuery struct{ Adapter string }

type SignalSourcesQuery struct{ Adapter string }

type SignalThreadsQuery struct{ Channel, ThreadID string }

type VocabularyQuery struct{}

// adapterBoundOut is the wire shape of one Channel or SignalSource an
// adapter reads: its name, opaque config and credential env prefix.
type adapterBoundOut struct {
	Name                string          `json:"name"`
	Config              json.RawMessage `json:"config,omitempty"`
	CredentialEnvPrefix string          `json:"credentialEnvPrefix,omitempty"`
}

type threadWire struct {
	ConversationID string `json:"conversationId"`
	CorrelationID  string `json:"correlationId"`
}

// adapterBinding is the part of a Channel or SignalSource spec the adapter
// projection reads.
type adapterBinding struct {
	name       string
	adapter    string
	config     *runtime.RawExtension
	hasSecrets bool
}

func newAdapterBinding(name, adapter string, config *runtime.RawExtension, hasSecrets bool) adapterBinding {
	return adapterBinding{name: name, adapter: adapter, config: config, hasSecrets: hasSecrets}
}

func (s *Server) registerChannelQueries() {
	_ = query.Register(s.Queries, s.listChannels)
	_ = query.Register(s.Queries, s.listSignalSources)
	_ = query.Register(s.Queries, s.signalThread)
	_ = query.Register(s.Queries, s.readVocabulary)
}

// listChannels lists the Channels served by the caller's adapter.
func (s *Server) listChannels(q ChannelListQuery) ([]adapterBoundOut, error) {
	var list agentopsv1alpha1.ChannelList
	if err := s.Client.List(context.Background(), &list, client.InNamespace(s.Namespaces.Control)); err != nil {
		return nil, fmt.Errorf("list channels: %w", err)
	}
	bindings := make([]adapterBinding, 0, len(list.Items))
	for i := range list.Items {
		item := &list.Items[i]
		bindings = append(bindings, newAdapterBinding(item.Name, item.Spec.Adapter, item.Spec.Config, item.Spec.CredentialsSecretRef != nil))
	}
	return projectForAdapter(bindings, q.Adapter), nil
}

// listSignalSources lists the SignalSources served by the caller's adapter.
func (s *Server) listSignalSources(q SignalSourcesQuery) ([]adapterBoundOut, error) {
	var list agentopsv1alpha1.SignalSourceList
	if err := s.Client.List(context.Background(), &list, client.InNamespace(s.Namespaces.Control)); err != nil {
		return nil, fmt.Errorf("list signal sources: %w", err)
	}
	bindings := make([]adapterBinding, 0, len(list.Items))
	for i := range list.Items {
		item := &list.Items[i]
		bindings = append(bindings, newAdapterBinding(item.Name, item.Spec.Adapter, item.Spec.Config, item.Spec.CredentialsSecretRef != nil))
	}
	return projectForAdapter(bindings, q.Adapter), nil
}

// projectForAdapter keeps the bindings that name adapter and projects each
// to its wire shape. The result is never nil, so an empty list encodes as [].
func projectForAdapter(bindings []adapterBinding, adapter string) []adapterBoundOut {
	out := []adapterBoundOut{}
	for _, b := range bindings {
		if b.adapter != adapter {
			continue
		}
		o := adapterBoundOut{Name: b.name}
		if b.config != nil {
			o.Config = b.config.Raw
		}
		if b.hasSecrets {
			o.CredentialEnvPrefix = adapterkit.CredentialEnvPrefix(b.name)
		}
		out = append(out, o)
	}
	return out
}

// signalThread resolves the conversation threaded at one (channel, thread id)
// to the ids a signal adapter needs, nothing else of the record.
func (s *Server) signalThread(q SignalThreadsQuery) (threadWire, error) {
	var ch agentopsv1alpha1.Channel
	if err := s.Reader.Get(context.Background(), types.NamespacedName{Namespace: s.Namespaces.Control, Name: q.Channel}, &ch); err != nil {
		return threadWire{}, errThreadUnknown(q)
	}
	conv, err := s.Router.ConversationByThread(context.Background(), &ch, q.ThreadID)
	if err != nil {
		return threadWire{}, err
	}
	if conv == nil {
		return threadWire{}, errThreadUnknown(q)
	}
	if conv.CorrelationID == "" {
		return threadWire{}, &cqrs.Error{Code: cqrs.CodeConflict, Detail: "conversation predates correlation ids"}
	}
	return threadWire{ConversationID: conv.ID, CorrelationID: conv.CorrelationID}, nil
}

func errThreadUnknown(q SignalThreadsQuery) error {
	return &cqrs.Error{Code: cqrs.CodeNotFound, Detail: fmt.Sprintf("no thread %q known on channel %q", q.ThreadID, q.Channel)}
}

// readVocabulary serves the router's current vocabulary.
func (s *Server) readVocabulary(_ VocabularyQuery) (channelscontract.Vocabulary, error) {
	if s.Router == nil {
		return channelscontract.Vocabulary{}, &cqrs.Error{Code: cqrs.CodeUnavailable, Detail: "no chat router configured"}
	}
	return s.Router.Vocabulary(context.Background()), nil
}

// decodeAdapter reads the adapter parameter, refusing the retired 'type'
// spelling and a missing adapter, then scopes the caller to it.
func decodeAdapter(r *http.Request) (string, error) {
	name := r.URL.Query().Get(queryAdapter)
	if name == "" {
		if r.URL.Query().Get(queryType) != "" {
			return "", &cqrs.Error{Code: cqrs.CodeInvalidCommand, Detail: "the 'type' parameter was renamed to 'adapter' (it names the adapter CR)"}
		}
		return "", &cqrs.Error{Code: cqrs.CodeInvalidCommand, Detail: "missing adapter"}
	}
	if !scopeAllows(r, name) {
		return "", &cqrs.Error{Code: cqrs.CodeForbidden, Detail: "token is scoped to another channel type"}
	}
	return name, nil
}

func (s *Server) decodeChannelList(r *http.Request) (ChannelListQuery, error) {
	a, err := decodeAdapter(r)
	return ChannelListQuery{Adapter: a}, err
}

func (s *Server) decodeSignalSources(r *http.Request) (SignalSourcesQuery, error) {
	a, err := decodeAdapter(r)
	return SignalSourcesQuery{Adapter: a}, err
}

func (s *Server) decodeSignalThreads(r *http.Request) (SignalThreadsQuery, error) {
	channel := strings.TrimSpace(r.URL.Query().Get(queryChannel))
	threadID := strings.TrimSpace(r.URL.Query().Get(queryThreadID))
	if channel == "" || threadID == "" {
		return SignalThreadsQuery{}, &cqrs.Error{Code: cqrs.CodeInvalidCommand, Detail: "channel and threadId query parameters are both required"}
	}
	return SignalThreadsQuery{Channel: channel, ThreadID: threadID}, nil
}

// encodeVocabulary stamps the vocabulary revision header beside the body, so
// an adapter can tell a change without parsing it.
func (s *Server) encodeVocabulary(w http.ResponseWriter, resp cqrs.QueryResponse[channelscontract.Vocabulary]) {
	w.Header().Set(VocabularyRevisionHeader, resp.Data.Revision)
	httptransport.WriteJSON(w, http.StatusOK, resp.Data)
}
