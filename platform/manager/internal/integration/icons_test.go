// GET /state/icons/{ref} (entity-icons design D-11): the one door a
// browser reaches for a non-aops: icon reference's stored bytes.
package integration

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

func TestStateIconGetServesAStoredIconsBytesAndContentType(t *testing.T) {
	ctx := context.Background()
	srv := apiServer()
	ref := "mdi:state-icon-get"
	if err := stores.Icons.Put(ctx, state.Key(ref), state.Icon{
		ContentType: "image/svg+xml",
		Data:        []byte("<svg>state-icon-get</svg>"),
		FetchedAt:   time.Now(),
	}); err != nil {
		t.Fatal(err)
	}

	rec := adapterReq(srv, "GET", "/state/icons?ref="+url.QueryEscape(ref), nil, testMasterToken)
	if rec.Code != 200 {
		t.Fatalf("code = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/svg+xml" {
		t.Fatalf("Content-Type = %q, want image/svg+xml", ct)
	}
	if rec.Body.String() != "<svg>state-icon-get</svg>" {
		t.Fatalf("body = %q", rec.Body.String())
	}
}

// A URL reference carries its own "//" — ?ref= must carry it whole, where a
// path segment would have been redirected by net/http's own path cleaning
// before ever reaching the handler (measured, not assumed).
func TestStateIconGetServesAURLReferenceWithEmbeddedSlashes(t *testing.T) {
	ctx := context.Background()
	srv := apiServer()
	ref := "https://example.com/logos/widget.svg"
	if err := stores.Icons.Put(ctx, state.Key(ref), state.Icon{
		ContentType: "image/svg+xml",
		Data:        []byte("<svg>widget</svg>"),
		FetchedAt:   time.Now(),
	}); err != nil {
		t.Fatal(err)
	}

	rec := adapterReq(srv, "GET", "/state/icons?ref="+url.QueryEscape(ref), nil, testMasterToken)
	if rec.Code != 200 {
		t.Fatalf("code = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if rec.Body.String() != "<svg>widget</svg>" {
		t.Fatalf("body = %q", rec.Body.String())
	}
}

func TestStateIconGetUnknownReferenceIs404(t *testing.T) {
	srv := apiServer()
	rec := adapterReq(srv, "GET", "/state/icons?ref=mdi:does-not-exist", nil, testMasterToken)
	if rec.Code != 404 {
		t.Fatalf("code = %d, want 404: %s", rec.Code, rec.Body.String())
	}
}

// Same stateAuth as every other /state/* route — a plain reader denied the
// chance to call stateAccess on an adapter's own CR never reaches an icon
// either.
func TestStateIconGetRequiresStateAuth(t *testing.T) {
	srv := apiServer()
	rec := adapterReq(srv, "GET", "/state/icons?ref=mdi:does-not-exist", nil, "wrong")
	if rec.Code != 401 {
		t.Fatalf("code = %d, want 401: %s", rec.Code, rec.Body.String())
	}
}

// onlyParams's "name what's wrong" discipline applies here too.
func TestStateIconGetRefusesAnUnknownQueryParameter(t *testing.T) {
	srv := apiServer()
	rec := adapterReq(srv, "GET", "/state/icons?ref=mdi:x&bogus=1", nil, testMasterToken)
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "bogus") {
		t.Fatalf("code = %d, body = %s, want 400 naming bogus", rec.Code, rec.Body.String())
	}
}
