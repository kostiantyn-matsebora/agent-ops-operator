// Package trigger is the config module's HTTP door and live feed. It decodes a
// request, runs one use case and encodes the answer; it holds no rule.
package trigger

import (
	"context"
	"errors"
	"net/http"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/config/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/config/handler/browse"
)

const (
	pathKind = "kind"
	pathName = "name"

	fieldError = "error"

	// DeltaEvent is the stream event carrying one changed object.
	DeltaEvent = "delta"
)

// Browse runs the browse queries.
type Browse interface {
	Kinds() []contract.KindInfo
	Inventory(kind string) ([]contract.InventoryRow, error)
	Detail(ctx context.Context, kind, name string) (contract.Detail, error)
	Row(kind string, o *kernel.Object) contract.InventoryRow
	DetailOf(kind string, obj *kernel.Object) contract.Detail
}

// Findings runs the findings query.
type Findings interface {
	Findings() []contract.Finding
}

// Kinds is GET /api/config/kinds.
func Kinds(b Browse) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		core.WriteJSON(w, http.StatusOK, b.Kinds())
	})
}

// Inventory is GET /api/config/{kind}.
func Inventory(b Browse) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rows, err := b.Inventory(r.PathValue(pathKind))
		if err != nil {
			writeBrowseError(w, err)
			return
		}
		core.WriteJSON(w, http.StatusOK, rows)
	})
}

// Detail is GET /api/config/{kind}/{name}.
func Detail(b Browse) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		out, err := b.Detail(r.Context(), r.PathValue(pathKind), r.PathValue(pathName))
		if err != nil {
			writeBrowseError(w, err)
			return
		}
		core.WriteJSON(w, http.StatusOK, out)
	})
}

// FindingsList is GET /api/config/findings.
func FindingsList(f Findings) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		core.WriteJSON(w, http.StatusOK, f.Findings())
	})
}

func writeBrowseError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, browse.ErrUnknownKind), errors.Is(err, browse.ErrNotFound):
		core.WriteJSON(w, http.StatusNotFound, map[string]string{fieldError: err.Error()})
	default:
		core.WriteJSON(w, http.StatusInternalServerError, map[string]string{fieldError: err.Error()})
	}
}

// DeltaEventPayload is one changed object as the browser receives it: the
// identity of what moved plus the object PROJECTED into the shapes this module
// serves for it, from the same functions the snapshots use, so an applied view
// cannot be a shape a re-fetch would never produce.
type DeltaEventPayload struct {
	Type   string                 `json:"type"`
	Kind   string                 `json:"kind"`
	Name   string                 `json:"name,omitempty"`
	Row    *contract.InventoryRow `json:"row,omitempty"`
	Detail *contract.Detail       `json:"detail,omitempty"`
}

// Project projects one cache delta.
//
// A DELETE carries its identity and type ALONE: there is no object left to
// project. A RESYNC likewise: its whole meaning is "stop trusting what you hold
// and read the snapshot". A Pipeline's detail carries the manager's RESOLVED
// capabilities, which cannot be fetched per delta per browser, so none is sent
// and that one view re-reads.
func Project(b Browse, d core.Delta) DeltaEventPayload {
	ev := DeltaEventPayload{Type: d.Type, Kind: d.Kind, Name: d.Name}
	if d.Object == nil || d.Type == "DELETED" || d.Type == core.DeltaResync || !browse.Known(d.Kind) {
		return ev
	}
	row := b.Row(d.Kind, d.Object)
	ev.Row = &row
	if d.Kind != kernel.KindPipelines {
		det := b.DetailOf(d.Kind, d.Object)
		ev.Detail = &det
	}
	return ev
}

// Feed emits every cache change as a DeltaEvent until the connection ends.
func Feed(b Browse, deltas func() (<-chan core.Delta, func())) core.Feed {
	return core.SubscribedFeed(DeltaEvent, deltas, func(_ *http.Request, d core.Delta) any {
		return Project(b, d)
	})
}
