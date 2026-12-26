// Package iconfetch is the manager's own narrow fetch for a non-aops: icon
// reference (entity-icons design D-11): a <set>:<name> or an https:// URL,
// never the bundled set, which the console resolves client-side on its own.
//
// The fetch is deliberately narrow: an Accept header naming only the five
// image types the manager will store, a Content-Type check on the response
// whatever the reference's own extension claimed, a size cap enforced while
// reading, a timeout per attempt, a redirect cap with the SSRF floor
// re-applied on every hop, and SVG sanitization before the bytes are handed
// back for storage. Nothing here decides WHEN to fetch — that is the
// reconciler's own trigger, keyed on the reference (fetch.go's caller).
package iconfetch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// DefaultServiceTemplate is where a <set>:<name> reference resolves when no
// chart value overrides it (global.agentops.iconFetch.serviceTemplate,
// docs/configuration.md) — the same default model/icon.ts's own
// ICON_SERVICE constant carried before D-11 moved the fetch server-side.
const DefaultServiceTemplate = "https://api.iconify.design/{prefix}/{name}.svg"

// DefaultSizeCap is the fetch's own byte ceiling, enforced while reading
// (global.agentops.iconFetch.sizeCapBytes).
const DefaultSizeCap int64 = 256 * 1024

// DefaultTimeout bounds one attempt, redirects included
// (global.agentops.iconFetch.timeoutSeconds).
const DefaultTimeout = 5 * time.Second

// maxRedirects is the fetch's own hop cap (design D-11): "followed up to 3
// hops, each re-checked against every rule below" — not merely cosmetic,
// since the SSRF floor and the Content-Type check both apply per hop.
const maxRedirects = 3

// acceptHeader lists only the five image types D-11 allows, so a server that
// would answer something else for an unknown path cannot smuggle it past the
// Content-Type check below by also lying about Accept negotiation.
const acceptHeader = "image/svg+xml, image/png, image/webp, image/jpeg, image/gif"

// allowedContentTypes is the exact set a response's Content-Type must name,
// whatever the reference's own extension claimed.
var allowedContentTypes = map[string]bool{
	"image/svg+xml": true,
	"image/png":     true,
	"image/webp":    true,
	"image/jpeg":    true,
	"image/gif":     true,
}

// namedRef matches model/icon.ts's own named(): <set>:<name>, case-folded,
// never a URL scheme.
var namedRef = regexp.MustCompile(`^([a-z0-9-]+):([a-z0-9-]+)$`)

// urlRef matches model/icon.ts's own isUrl().
var urlRef = regexp.MustCompile(`(?i)^https?://`)

// ErrNotFetchable is returned by Fetch for a reference this package never
// fetches: empty, or an aops: name (bundled, resolved client-side).
var ErrNotFetchable = errors.New("iconfetch: reference does not need fetching")

// NeedsFetch reports whether ref names something this package must fetch:
// never an aops: reference and never an empty one.
func NeedsFetch(ref string) bool {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" {
		return false
	}
	if m := namedRef.FindStringSubmatch(strings.ToLower(trimmed)); m != nil && m[1] == "aops" {
		return false
	}
	return true
}

// Config is the fetch's own bounds, chart-configurable
// (global.agentops.iconFetch.*, docs/configuration.md). The zero value is
// not usable directly — DefaultConfig gives every bound its documented
// default, and a caller overrides only what the chart set.
type Config struct {
	ServiceTemplate string
	SizeCap         int64
	Timeout         time.Duration
}

// DefaultConfig is Config with every bound at its documented default.
func DefaultConfig() Config {
	return Config{ServiceTemplate: DefaultServiceTemplate, SizeCap: DefaultSizeCap, Timeout: DefaultTimeout}
}

// resolveURL turns ref into the URL to fetch: a URL reference names its own
// host, a <set>:<name> reference resolves against cfg.ServiceTemplate —
// model/icon.ts's own resolveOnce, mirrored server-side.
func resolveURL(ref string, cfg Config) (string, error) {
	if urlRef.MatchString(ref) {
		return ref, nil
	}
	if m := namedRef.FindStringSubmatch(strings.ToLower(ref)); m != nil {
		if cfg.ServiceTemplate == "" {
			return "", fmt.Errorf("iconfetch: %q names a set but no service template is configured", ref)
		}
		out := strings.ReplaceAll(cfg.ServiceTemplate, "{prefix}", url.PathEscape(m[1]))
		out = strings.ReplaceAll(out, "{name}", url.PathEscape(m[2]))
		return out, nil
	}
	return "", fmt.Errorf("iconfetch: %q names neither a URL nor a <set>:<name> reference", ref)
}

// isDisallowedIP is the SSRF floor itself: private (RFC 1918 and its IPv6
// equivalent, ULA), loopback or link-local, refused on every hop.
func isDisallowedIP(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified()
}

// dialFunc is a net.Dialer.DialContext-shaped hook, injected so a test can
// exercise the fetch's other bounds (Accept, Content-Type, size cap,
// timeout, redirect cap) against a local httptest server without the SSRF
// floor refusing the loopback address a test server necessarily listens on.
// Fetch itself always wires ssrfGuardedDialer.
type dialFunc = func(ctx context.Context, network, addr string) (net.Conn, error)

// ssrfGuardedDialer refuses to connect when the resolved address is private,
// loopback or link-local — applied on EVERY connection the fetch's client
// makes, including each redirect hop, since http.Transport dials fresh per
// hop. The address connected to is the exact one checked: a second DNS
// answer cannot substitute a disallowed address between the check and the
// dial, because the dial targets the resolved IP directly, never addr's
// hostname again.
func ssrfGuardedDialer(timeout time.Duration) dialFunc {
	dialer := &net.Dialer{Timeout: timeout}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, fmt.Errorf("iconfetch: %q: %w", addr, err)
		}
		if ip := net.ParseIP(host); ip != nil {
			if isDisallowedIP(ip) {
				return nil, fmt.Errorf("iconfetch: %s is disallowed by the SSRF floor", ip)
			}
			return dialer.DialContext(ctx, network, addr)
		}
		ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, fmt.Errorf("iconfetch: resolve %q: %w", host, err)
		}
		if len(ips) == 0 {
			return nil, fmt.Errorf("iconfetch: %q resolved to no address", host)
		}
		for _, ip := range ips {
			if isDisallowedIP(ip.IP) {
				return nil, fmt.Errorf("iconfetch: %q resolves to %s, disallowed by the SSRF floor", host, ip.IP)
			}
		}
		return dialer.DialContext(ctx, network, net.JoinHostPort(ips[0].IP.String(), port))
	}
}

// firstContentType strips a charset or other parameter, the same way a
// browser treats "image/svg+xml; charset=utf-8" as the type alone.
func firstContentType(h string) string {
	if i := strings.IndexByte(h, ';'); i >= 0 {
		h = h[:i]
	}
	return strings.ToLower(strings.TrimSpace(h))
}

// Fetch retrieves ref's icon under every D-11 bound. ErrNotFetchable for a
// reference NeedsFetch reports false for.
func Fetch(ctx context.Context, ref string, cfg Config) (state.Icon, error) {
	return fetch(ctx, ref, cfg, nil)
}

// fetch is Fetch's own body, with the dialer injectable for tests (dialFunc's
// own doc comment). A nil dial wires the real ssrfGuardedDialer.
func fetch(ctx context.Context, ref string, cfg Config, dial dialFunc) (state.Icon, error) {
	if !NeedsFetch(ref) {
		return state.Icon{}, ErrNotFetchable
	}
	if cfg.SizeCap <= 0 {
		cfg.SizeCap = DefaultSizeCap
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = DefaultTimeout
	}
	target, err := resolveURL(strings.TrimSpace(ref), cfg)
	if err != nil {
		return state.Icon{}, err
	}
	if dial == nil {
		dial = ssrfGuardedDialer(cfg.Timeout)
	}

	client := &http.Client{
		Transport: &http.Transport{DialContext: dial},
		Timeout:   cfg.Timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxRedirects {
				return fmt.Errorf("iconfetch: more than %d redirects", maxRedirects)
			}
			if !urlRef.MatchString(req.URL.String()) {
				return fmt.Errorf("iconfetch: redirect to a non-http(s) URL refused")
			}
			return nil
		},
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return state.Icon{}, fmt.Errorf("iconfetch: build request for %q: %w", ref, err)
	}
	req.Header.Set("Accept", acceptHeader)

	resp, err := client.Do(req)
	if err != nil {
		return state.Icon{}, fmt.Errorf("iconfetch: fetch %q: %w", ref, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return state.Icon{}, fmt.Errorf("iconfetch: fetch %q: status %d", ref, resp.StatusCode)
	}

	contentType := firstContentType(resp.Header.Get("Content-Type"))
	if !allowedContentTypes[contentType] {
		return state.Icon{}, fmt.Errorf("iconfetch: fetch %q: Content-Type %q is not one of the five allowed image types", ref, resp.Header.Get("Content-Type"))
	}

	// The cap is enforced WHILE reading, not after: a LimitReader of
	// cap+1 bytes lets a response of exactly cap+1 read in full, so the
	// length check below still catches it — one extra byte read, never
	// an unbounded one.
	data, err := io.ReadAll(io.LimitReader(resp.Body, cfg.SizeCap+1))
	if err != nil {
		return state.Icon{}, fmt.Errorf("iconfetch: read %q: %w", ref, err)
	}
	if int64(len(data)) > cfg.SizeCap {
		return state.Icon{}, fmt.Errorf("iconfetch: fetch %q: exceeds the %d-byte size cap", ref, cfg.SizeCap)
	}

	if contentType == "image/svg+xml" {
		data, err = SanitizeSVG(data)
		if err != nil {
			return state.Icon{}, fmt.Errorf("iconfetch: sanitize %q: %w", ref, err)
		}
	}

	return state.Icon{ContentType: contentType, Data: data, FetchedAt: time.Now().UTC()}, nil
}
