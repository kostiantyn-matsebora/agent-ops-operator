package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	httptransport "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-http"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-query"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/chat"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/controller"
)

type ChannelListQuery struct{ Adapter string }

type SignalSourcesQuery struct{ Adapter string }

type SignalThreadsQuery struct{ Channel, ThreadID string }

type VocabularyQuery struct{}

type chanOut struct {
	Name                string          `json:"name"`
	Config              json.RawMessage `json:"config,omitempty"`
	CredentialEnvPrefix string          `json:"credentialEnvPrefix,omitempty"`
}

type srcOut struct {
	Name                string          `json:"name"`
	Config              json.RawMessage `json:"config,omitempty"`
	CredentialEnvPrefix string          `json:"credentialEnvPrefix,omitempty"`
}

type threadWire struct {
	ConversationID string `json:"conversationId"`
	CorrelationID  string `json:"correlationId"`
}

// decodeAdapter reads the adapter parameter, refusing the retired 'type'
// spelling and a missing adapter, then scopes the caller to it.
func decodeAdapter(r *http.Request) (string, error) {
	name := r.URL.Query().Get("adapter")
	if name == "" {
		if r.URL.Query().Get("type") != "" {
			return "", &cqrs.Error{Code: cqrs.CodeInvalidCommand, Detail: "the 'type' parameter was renamed to 'adapter' (it names the adapter CR)"}
		}
		return "", &cqrs.Error{Code: cqrs.CodeInvalidCommand, Detail: "missing adapter"}
	}
	if !scopeAllows(r, name) {
		return "", &cqrs.Error{Code: cqrs.CodeForbidden, Detail: "token is scoped to another channel type"}
	}
	return name, nil
}

func (s *Server) registerChannelQueries() {
	_ = query.Register(s.Queries, func(q ChannelListQuery) ([]chanOut, error) {
		var list agentopsv1alpha1.ChannelList
		if err := s.Client.List(context.Background(), &list, client.InNamespace(s.Namespaces.Control)); err != nil {
			return nil, err
		}
		out := []chanOut{}
		for i := range list.Items {
			ch := &list.Items[i]
			if ch.Spec.Adapter != q.Adapter {
				continue
			}
			c := chanOut{Name: ch.Name}
			if ch.Spec.Config != nil {
				c.Config = ch.Spec.Config.Raw
			}
			if ch.Spec.CredentialsSecretRef != nil {
				c.CredentialEnvPrefix = controller.CredentialEnvPrefix(ch.Name)
			}
			out = append(out, c)
		}
		return out, nil
	})
	_ = query.Register(s.Queries, func(q SignalSourcesQuery) ([]srcOut, error) {
		var list agentopsv1alpha1.SignalSourceList
		if err := s.Client.List(context.Background(), &list, client.InNamespace(s.Namespaces.Control)); err != nil {
			return nil, err
		}
		out := []srcOut{}
		for i := range list.Items {
			src := &list.Items[i]
			if src.Spec.Adapter != q.Adapter {
				continue
			}
			o := srcOut{Name: src.Name}
			if src.Spec.Config != nil {
				o.Config = src.Spec.Config.Raw
			}
			if src.Spec.CredentialsSecretRef != nil {
				o.CredentialEnvPrefix = controller.CredentialEnvPrefix(src.Name)
			}
			out = append(out, o)
		}
		return out, nil
	})
	_ = query.Register(s.Queries, func(q SignalThreadsQuery) (threadWire, error) {
		var ch agentopsv1alpha1.Channel
		if err := s.Reader.Get(context.Background(), types.NamespacedName{Namespace: s.Namespaces.Control, Name: q.Channel}, &ch); err != nil {
			return threadWire{}, &cqrs.Error{Code: cqrs.CodeNotFound, Detail: fmt.Sprintf("no thread %q known on channel %q", q.ThreadID, q.Channel)}
		}
		conv, err := s.Router.ConversationByThread(context.Background(), &ch, q.ThreadID)
		if err != nil {
			return threadWire{}, err
		}
		if conv == nil {
			return threadWire{}, &cqrs.Error{Code: cqrs.CodeNotFound, Detail: fmt.Sprintf("no thread %q known on channel %q", q.ThreadID, q.Channel)}
		}
		if conv.CorrelationID == "" {
			return threadWire{}, &cqrs.Error{Code: cqrs.CodeConflict, Detail: "conversation predates correlation ids"}
		}
		return threadWire{ConversationID: conv.ID, CorrelationID: conv.CorrelationID}, nil
	})
	_ = query.Register(s.Queries, func(q VocabularyQuery) (chat.Vocabulary, error) {
		if s.Router == nil {
			return chat.Vocabulary{}, &cqrs.Error{Code: cqrs.CodeUnavailable, Detail: "no chat router configured"}
		}
		return s.Router.Vocabulary(context.Background()), nil
	})
}

func (s *Server) channelListBinding() http.HandlerFunc {
	s.ensureCommands()
	return httptransport.Query(s.Queries,
		func(r *http.Request) (ChannelListQuery, error) {
			a, err := decodeAdapter(r)
			return ChannelListQuery{Adapter: a}, err
		},
		func(w http.ResponseWriter, resp cqrs.QueryResponse[[]chanOut]) { writeJSON(w, 200, resp.Data) })
}

func (s *Server) signalSourcesBinding() http.HandlerFunc {
	s.ensureCommands()
	return httptransport.Query(s.Queries,
		func(r *http.Request) (SignalSourcesQuery, error) {
			a, err := decodeAdapter(r)
			return SignalSourcesQuery{Adapter: a}, err
		},
		func(w http.ResponseWriter, resp cqrs.QueryResponse[[]srcOut]) { writeJSON(w, 200, resp.Data) })
}

func (s *Server) signalThreadsBinding() http.HandlerFunc {
	s.ensureCommands()
	return httptransport.Query(s.Queries,
		func(r *http.Request) (SignalThreadsQuery, error) {
			channel := strings.TrimSpace(r.URL.Query().Get("channel"))
			threadID := strings.TrimSpace(r.URL.Query().Get("threadId"))
			if channel == "" || threadID == "" {
				return SignalThreadsQuery{}, &cqrs.Error{Code: cqrs.CodeInvalidCommand, Detail: "channel and threadId query parameters are both required"}
			}
			return SignalThreadsQuery{Channel: channel, ThreadID: threadID}, nil
		},
		func(w http.ResponseWriter, resp cqrs.QueryResponse[threadWire]) { writeJSON(w, 200, resp.Data) })
}

func (s *Server) vocabularyBinding() http.HandlerFunc {
	s.ensureCommands()
	return httptransport.Query(s.Queries,
		func(r *http.Request) (VocabularyQuery, error) { return VocabularyQuery{}, nil },
		func(w http.ResponseWriter, resp cqrs.QueryResponse[chat.Vocabulary]) {
			w.Header().Set(VocabularyRevisionHeader, resp.Data.Revision)
			writeJSON(w, 200, resp.Data)
		})
}