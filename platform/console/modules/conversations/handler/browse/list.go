package browse

import (
	"sort"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/domain"
)

// Query is one list request: the server-side filter, the page window and whether
// only the counts are wanted. Filtering happens HERE, not in the browser: an
// event storm makes thousands of conversations, and shipping them all so the
// client can hide most is how a viewer becomes an API-server problem.
type Query struct {
	Filter contract.Filter
	Limit  int
	Offset int
	// CountOnly answers the totals and scopes without a page of rows: the
	// navigation badge wants the number, not rows it would throw away.
	CountOnly bool
	// Reader is the asking person's opaque key, "" for the channel-wide answer.
	Reader string
}

// List answers the conversations list. Unreadness is answered for WHOEVER IS
// ASKING; with no salt projected, or under a shared token, the reader is "" and
// every viewer gets the channel-wide answer.
func (h *Handler) List(q Query) contract.Page {
	basis := h.basis(q.Reader)
	convs := h.cluster.List(kernel.KindConversations)
	ids := domain.NamesByID(convs)
	var all []contract.Summary
	parents := map[string]string{}
	scopes := map[string]int{}
	for _, o := range convs {
		s := domain.Summarize(o, basis)
		domain.NameTheParent(&s, ids)
		s.RunCount = len(s.Runs)
		// Run history is DROPPED from list rows: a result is a whole agent
		// message, and thousands of them do not belong in a listing.
		s.Runs = nil
		// Counted BEFORE the filter, always: a count that moved because the view
		// narrowed would let a filter hide a backlog without saying so.
		domain.AccumulateScopeCounts(scopes, s)
		if s.CausedBy != nil {
			parents[s.Name] = s.CausedBy.Parent
		}
		if domain.Matches(q.Filter, &s) {
			all = append(all, s)
		}
	}
	// Newest activity first: the only ordering that stays useful at thousands.
	sort.Slice(all, func(i, j int) bool { return domain.SortKey(all[i]) > domain.SortKey(all[j]) })

	// unreadTotal IS scopes["open"]: the rail's badge and the Inbox's own Open row
	// read the same number, computed once.
	page := contract.Page{Total: len(all), UnreadTotal: scopes["open"], Scopes: scopes}
	if q.CountOnly {
		page.Items = []contract.Summary{}
		return page
	}
	page.Items = domain.PageByTree(all, parents, q.Offset, q.Limit)
	page.Offset, page.Limit = q.Offset, q.Limit
	page.Scopes = nil
	page.Facets = domain.Facets(convs, basis.Pipelines)
	return page
}

// entityIcons is the (kind, name) → icon map for a surface that holds only a
// name: a conversation row showing its originating Pipeline's icon, a signal
// card showing its SignalSource's. Keyed "kind/name", covering every authored
// kind, the value the DECLARED icon string verbatim, possibly empty.
func (h *Handler) entityIcons() map[string]string {
	out := map[string]string{}
	for _, kind := range h.kinds {
		for _, o := range h.cluster.List(kind) {
			out[kind+"/"+o.Metadata.Name] = kernel.IconOf(o)
		}
	}
	return out
}

// RouteActivity counts the conversations each route node opened, for the
// topology's badges.
func (h *Handler) RouteActivity() map[string]contract.Activity {
	return domain.RouteActivity(h.cluster.List(kernel.KindConversations),
		h.cluster.List(kernel.KindPipelines), h.cluster.List(kernel.KindCoordinators))
}

// UnjoinedPipelines lists the pipelines whose channels do not include the
// console channel, sorted.
func (h *Handler) UnjoinedPipelines(consoleChannel string) []string {
	if consoleChannel == "" {
		return []string{}
	}
	out := domain.UnjoinedPipelines(h.cluster.List(kernel.KindPipelines), consoleChannel)
	sort.Strings(out)
	return out
}
