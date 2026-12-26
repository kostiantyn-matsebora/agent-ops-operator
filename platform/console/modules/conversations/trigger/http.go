package trigger

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/handler/batch"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/handler/browse"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/handler/send"
)

const (
	fieldError = "error"
	// maxBody bounds a request body.
	maxBody = 64 << 10
	// maxLimit is the largest page a client may ask for.
	maxLimit = 500

	paramPhase, paramPipeline, paramProfile = "phase", "pipeline", "profile"
	paramChannel, paramSearch               = "channel", "search"
	paramErrored, paramUnread, paramMine    = "errored", "unread", "mine"
	paramMaxAge, paramLimit, paramOffset    = "maxAgeSeconds", "limit", "offset"
	paramCount                              = "count"
)

// Reads are the read use cases.
type Reads interface {
	List(q browse.Query) contract.Page
	Detail(name, reader string) (contract.Detail, bool)
	Graph(name string) (contract.Graph, bool)
	ChannelFeed() contract.ChannelFeed
	Sources() contract.Sources
}

// Readers keys a reader.
type Readers interface {
	ReaderKey(identity string) string
}

// Sends starts and replies.
type Sends interface {
	Start(ctx context.Context, in send.StartRequest) (contract.Started, *contract.Refusal)
	Reply(ctx context.Context, in send.ReplyRequest) (contract.Message, *contract.Refusal)
}

// Batches are the batch use cases.
type Batches interface {
	Close(ctx context.Context, names []string, includeWorking bool, actor string) (*batch.Outcome, *contract.Refusal)
	Delete(ctx context.Context, names []string, actor string) (*batch.Outcome, *contract.Refusal)
	MarkRead(ctx context.Context, names []string, actor, reader string) (*batch.Outcome, *contract.Refusal)
	MarkUnread(ctx context.Context, names []string, actor, reader string) (*batch.Outcome, *contract.Refusal)
}

// Lifecycle are the single-conversation verbs.
type Lifecycle interface {
	Reopen(ctx context.Context, name, actor string) *contract.Refusal
	ResetContext(ctx context.Context, name, actor string) *contract.Refusal
}

// Vocabularies lists what a message can address.
type Vocabularies interface {
	Vocabulary(ctx context.Context) contract.Vocabulary
}

// RequireIdentity refuses a request carrying no identity, writing the refusal.
type RequireIdentity func(w http.ResponseWriter, r *http.Request) bool

// statusOf maps a refusal to its HTTP status.
func statusOf(kind contract.RefusalKind) int {
	switch kind {
	case contract.RefusedInvalid:
		return http.StatusBadRequest
	case contract.RefusedForbidden:
		return http.StatusForbidden
	case contract.RefusedNotFound:
		return http.StatusNotFound
	case contract.RefusedConflict:
		return http.StatusConflict
	case contract.RefusedUnavailable:
		return http.StatusServiceUnavailable
	default:
		return http.StatusBadGateway
	}
}

func refuse(w http.ResponseWriter, ref *contract.Refusal) {
	body := map[string]string{fieldError: ref.Message}
	for k, v := range ref.Detail {
		body[k] = v
	}
	core.WriteJSON(w, statusOf(ref.Kind), body)
}

func notFound(w http.ResponseWriter, name string) {
	core.WriteJSON(w, http.StatusNotFound, map[string]string{fieldError: "conversation " + name + " not found"})
}

func decode(w http.ResponseWriter, r *http.Request, into any, shape string) bool {
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(into); err != nil {
		core.WriteJSON(w, http.StatusBadRequest, map[string]string{fieldError: shape})
		return false
	}
	return true
}

// List is GET /api/conversations/.
func List(rd Reads, readers Readers) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		limit, offset := parsePaging(q)
		count, _ := strconv.ParseBool(q.Get(paramCount))
		page := rd.List(browse.Query{
			Filter: parseFilter(q), Limit: limit, Offset: offset, CountOnly: count,
			Reader: readers.ReaderKey(core.Identity(r)),
		})
		core.WriteJSON(w, http.StatusOK, page)
	})
}

func parseFilter(q url.Values) contract.Filter {
	f := contract.Filter{
		Phase: q.Get(paramPhase), Pipeline: q.Get(paramPipeline), Profile: q.Get(paramProfile),
		Channel: q.Get(paramChannel), Search: q.Get(paramSearch),
	}
	f.Errored, _ = strconv.ParseBool(q.Get(paramErrored))
	f.Unread, _ = strconv.ParseBool(q.Get(paramUnread))
	f.Mine, _ = strconv.ParseBool(q.Get(paramMine))
	if v, err := strconv.ParseFloat(q.Get(paramMaxAge), 64); err == nil {
		f.MaxAge = v
	}
	return f
}

// parsePaging reads the page window: limit (1..maxLimit, default one page) and a
// non-negative offset.
func parsePaging(q url.Values) (limit, offset int) {
	limit = contract.PageSize
	if n, err := strconv.Atoi(q.Get(paramLimit)); err == nil && n > 0 && n <= maxLimit {
		limit = n
	}
	offset, _ = strconv.Atoi(q.Get(paramOffset))
	return limit, max(offset, 0)
}

// Detail is GET /api/conversations/{name}.
func Detail(rd Reads, readers Readers) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue(PathName)
		d, ok := rd.Detail(name, readers.ReaderKey(core.Identity(r)))
		if !ok {
			notFound(w, name)
			return
		}
		core.WriteJSON(w, http.StatusOK, d)
	})
}

// Graph is GET /api/conversations/{name}/graph.
func Graph(rd Reads) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue(PathName)
		g, ok := rd.Graph(name)
		if !ok {
			notFound(w, name)
			return
		}
		core.WriteJSON(w, http.StatusOK, g)
	})
}

// ChannelFeed is GET /api/conversations/channel-feed.
func ChannelFeed(rd Reads) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		core.WriteJSON(w, http.StatusOK, rd.ChannelFeed())
	})
}

// Sources is GET /api/conversations/sources.
func Sources(rd Reads) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		core.WriteJSON(w, http.StatusOK, rd.Sources())
	})
}

// VocabularyList is GET /api/conversations/vocabulary.
func VocabularyList(v Vocabularies) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		core.WriteJSON(w, http.StatusOK, v.Vocabulary(r.Context()))
	})
}

// Start is POST /api/conversations/start.
func Start(s Sends) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Source string `json:"source,omitempty"`
			Task   string `json:"task"`
		}
		if !decode(w, r, &in, `need {"task":"…"}`) {
			return
		}
		res, ref := s.Start(r.Context(), send.StartRequest{Source: in.Source, Task: in.Task, Identity: core.Identity(r)})
		if ref != nil {
			refuse(w, ref)
			return
		}
		core.WriteJSON(w, http.StatusAccepted, res)
	})
}

// Reply is POST /api/conversations/{name}/messages.
func Reply(s Sends) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Text string `json:"text"`
		}
		if !decode(w, r, &in, `need {"text":"…"}`) {
			return
		}
		msg, ref := s.Reply(r.Context(), send.ReplyRequest{Name: r.PathValue(PathName), Text: in.Text, Identity: core.Identity(r)})
		if ref != nil {
			refuse(w, ref)
			return
		}
		core.WriteJSON(w, http.StatusAccepted, msg)
	})
}

type namesBody struct {
	Names          []string `json:"names"`
	IncludeWorking bool     `json:"includeWorking,omitempty"`
}

const namesShape = `need {"names":["…"]}`

func writeBatch(w http.ResponseWriter, out *batch.Outcome, ref *contract.Refusal, totals ...string) {
	if ref != nil {
		refuse(w, ref)
		return
	}
	// 200 for a mixed batch: the request was executed, and a partial result is
	// the normal outcome rather than a transport failure.
	body := map[string]any{"results": out.Results}
	for _, key := range totals {
		body[key] = out.Totals[key]
	}
	core.WriteJSON(w, http.StatusOK, body)
}

// Close is POST /api/conversations/close.
func Close(b Batches) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in namesBody
		if !decode(w, r, &in, namesShape) {
			return
		}
		out, ref := b.Close(r.Context(), in.Names, in.IncludeWorking, core.Identity(r))
		writeBatch(w, out, ref, contract.OutcomeClosed, contract.OutcomeSkipped, contract.OutcomeFailed)
	})
}

// Delete is POST /api/conversations/delete.
func Delete(b Batches) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in namesBody
		if !decode(w, r, &in, namesShape) {
			return
		}
		out, ref := b.Delete(r.Context(), in.Names, core.Identity(r))
		writeBatch(w, out, ref, contract.OutcomeDeleted, contract.OutcomeSkipped, contract.OutcomeFailed)
	})
}

// MarkRead is POST /api/conversations/read. It is authenticated and attributed
// but NOT write-gated: a watermark instructs no agent and starts no work, and a
// read-only console is exactly the install where an unread badge earns its keep.
func MarkRead(b Batches, readers Readers, require RequireIdentity) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in namesBody
		if !decode(w, r, &in, namesShape) || !require(w, r) {
			return
		}
		identity := core.Identity(r)
		out, ref := b.MarkRead(r.Context(), in.Names, identity, readers.ReaderKey(identity))
		writeBatch(w, out, ref, contract.OutcomeMarked, contract.OutcomeSkipped, contract.OutcomeFailed)
	})
}

// MarkUnread is POST /api/conversations/unread, the reverse rewind, attributed
// and un-gated on the same grounds as MarkRead.
func MarkUnread(b Batches, readers Readers, require RequireIdentity) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in namesBody
		if !decode(w, r, &in, namesShape) || !require(w, r) {
			return
		}
		identity := core.Identity(r)
		out, ref := b.MarkUnread(r.Context(), in.Names, identity, readers.ReaderKey(identity))
		writeBatch(w, out, ref, contract.OutcomeMarked, contract.OutcomeSkipped, contract.OutcomeFailed)
	})
}

// Reopen is POST /api/conversations/{name}/reopen.
func Reopen(l Lifecycle) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue(PathName)
		if ref := l.Reopen(r.Context(), name, core.Identity(r)); ref != nil {
			refuse(w, ref)
			return
		}
		core.WriteJSON(w, http.StatusOK, map[string]string{"outcome": "reopened", "name": name})
	})
}

// ResetContext is POST /api/conversations/{name}/reset-context.
func ResetContext(l Lifecycle) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue(PathName)
		if ref := l.ResetContext(r.Context(), name, core.Identity(r)); ref != nil {
			refuse(w, ref)
			return
		}
		core.WriteJSON(w, http.StatusAccepted, map[string]string{"outcome": "reset-context", "name": name})
	})
}
