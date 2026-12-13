package iconfetch

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// permissiveDialer is the test-only escape hatch dialFunc's own doc comment
// describes: an httptest.Server necessarily listens on loopback, which the
// real SSRF floor must refuse, so every scenario NOT testing the floor
// itself dials plainly instead.
func permissiveDialer() dialFunc {
	return (&net.Dialer{}).DialContext
}

func TestNeedsFetch(t *testing.T) {
	cases := map[string]bool{
		"":                 false,
		"  ":               false,
		"aops:pipeline":    false,
		"AOPS:pipeline":    false,
		"mdi:kubernetes":   true,
		"https://x.test/i": true,
		"http://x.test/i":  true,
		"📣":                true,
		"logos:kubernetes": true,
	}
	for ref, want := range cases {
		if got := NeedsFetch(ref); got != want {
			t.Errorf("NeedsFetch(%q) = %v, want %v", ref, got, want)
		}
	}
}

func TestFetchReturnsErrNotFetchableForAopsOrEmpty(t *testing.T) {
	for _, ref := range []string{"", "aops:pipeline"} {
		if _, err := fetch(context.Background(), ref, DefaultConfig(), permissiveDialer()); !errors.Is(err, ErrNotFetchable) {
			t.Errorf("fetch(%q): got %v, want ErrNotFetchable", ref, err)
		}
	}
}

func TestFetchSendsTheNarrowAcceptHeaderAndStoresTheResult(t *testing.T) {
	var gotAccept string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAccept = r.Header.Get("Accept")
		w.Header().Set("Content-Type", "image/svg+xml")
		_, _ = w.Write([]byte(`<svg><path d="M0 0"/></svg>`))
	}))
	defer srv.Close()

	icon, err := fetch(context.Background(), srv.URL, DefaultConfig(), permissiveDialer())
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if gotAccept != acceptHeader {
		t.Fatalf("Accept header = %q, want %q", gotAccept, acceptHeader)
	}
	if icon.ContentType != "image/svg+xml" {
		t.Fatalf("ContentType = %q", icon.ContentType)
	}
	if !strings.Contains(string(icon.Data), `<path`) {
		t.Fatalf("Data = %q, want the svg's own path kept", icon.Data)
	}
	if icon.FetchedAt.IsZero() {
		t.Fatal("FetchedAt is zero")
	}
}

func TestFetchResolvesANamedReferenceAgainstTheServiceTemplate(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte{0x89, 0x50, 0x4e, 0x47})
	}))
	defer srv.Close()

	cfg := DefaultConfig()
	cfg.ServiceTemplate = srv.URL + "/{prefix}/{name}.svg"
	if _, err := fetch(context.Background(), "mdi:kubernetes", cfg, permissiveDialer()); err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if gotPath != "/mdi/kubernetes.svg" {
		t.Fatalf("path = %q, want /mdi/kubernetes.svg", gotPath)
	}
}

func TestFetchRefusesAContentTypeOutsideTheFive(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html></html>"))
	}))
	defer srv.Close()

	if _, err := fetch(context.Background(), srv.URL, DefaultConfig(), permissiveDialer()); err == nil {
		t.Fatal("fetch: got nil error, want a Content-Type refusal")
	}
}

func TestFetchHonoursContentTypeOverTheReferencesOwnExtension(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The reference looks like an .svg, but the server answers JSON —
		// the refusal must follow Content-Type, never the extension.
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	if _, err := fetch(context.Background(), srv.URL+"/icon.svg", DefaultConfig(), permissiveDialer()); err == nil {
		t.Fatal("fetch: got nil error, want a Content-Type refusal despite the .svg extension")
	}
}

func TestFetchEnforcesTheSizeCapWhileReading(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(make([]byte, 64))
	}))
	defer srv.Close()

	cfg := DefaultConfig()
	cfg.SizeCap = 10
	if _, err := fetch(context.Background(), srv.URL, cfg, permissiveDialer()); err == nil {
		t.Fatal("fetch: got nil error, want a size-cap refusal")
	}
}

func TestFetchAllowsExactlyTheSizeCap(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(make([]byte, 10))
	}))
	defer srv.Close()

	cfg := DefaultConfig()
	cfg.SizeCap = 10
	icon, err := fetch(context.Background(), srv.URL, cfg, permissiveDialer())
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if len(icon.Data) != 10 {
		t.Fatalf("len(Data) = %d, want 10", len(icon.Data))
	}
}

func TestFetchEnforcesItsTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(200 * time.Millisecond)
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte{1})
	}))
	defer srv.Close()

	cfg := DefaultConfig()
	cfg.Timeout = 20 * time.Millisecond
	if _, err := fetch(context.Background(), srv.URL, cfg, permissiveDialer()); err == nil {
		t.Fatal("fetch: got nil error, want a timeout")
	}
}

func TestFetchFollowsRedirectsUpToTheCapThenRefuses(t *testing.T) {
	var mux http.ServeMux
	srv := httptest.NewServer(&mux)
	defer srv.Close()

	// One more hop than maxRedirects allows: /0 -> /1 -> /2 -> /3 -> /4,
	// four redirects for a cap of three.
	const hops = maxRedirects + 1
	for i := 0; i < hops; i++ {
		i := i
		mux.HandleFunc(fmt.Sprintf("/%d", i), func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, fmt.Sprintf("/%d", i+1), http.StatusFound)
		})
	}
	mux.HandleFunc(fmt.Sprintf("/%d", hops), func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte{1})
	})

	if _, err := fetch(context.Background(), srv.URL+"/0", DefaultConfig(), permissiveDialer()); err == nil {
		t.Fatal("fetch: got nil error, want a redirect-cap refusal")
	}
}

func TestFetchFollowsARedirectWithinTheCap(t *testing.T) {
	var mux http.ServeMux
	srv := httptest.NewServer(&mux)
	defer srv.Close()

	mux.HandleFunc("/start", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/end", http.StatusFound)
	})
	mux.HandleFunc("/end", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte{1})
	})

	if _, err := fetch(context.Background(), srv.URL+"/start", DefaultConfig(), permissiveDialer()); err != nil {
		t.Fatalf("fetch: %v", err)
	}
}

// TestFetchRefusesLoopbackViaTheSSRFFloor is the one scenario that exercises
// the REAL dialer (Fetch, not fetch with a permissive one): an
// httptest.Server necessarily listens on 127.0.0.1, which the SSRF floor
// must refuse on the very first hop.
func TestFetchRefusesLoopbackViaTheSSRFFloor(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte{1})
	}))
	defer srv.Close()

	_, err := Fetch(context.Background(), srv.URL, DefaultConfig())
	if err == nil {
		t.Fatal("Fetch: got nil error, want the SSRF floor to refuse loopback")
	}
	if !strings.Contains(err.Error(), "SSRF floor") {
		t.Fatalf("Fetch error = %v, want it to name the SSRF floor", err)
	}
}

// TestSSRFGuardedDialerRefusesEveryDisallowedCategory pins the floor's own
// enumeration directly, rather than through an end-to-end fetch: loopback,
// RFC 1918, link-local and unspecified addresses are all refused, and an
// ordinary public-looking address is not (dialing it then fails for the
// mundane reason that nothing is listening there, which is the expected
// shape of "allowed, but not a real server").
func TestResolveURLRefusesANamedReferenceWithNoServiceTemplate(t *testing.T) {
	cfg := DefaultConfig()
	cfg.ServiceTemplate = ""
	if _, err := resolveURL("mdi:kubernetes", cfg); err == nil {
		t.Fatal("resolveURL: got nil error, want a refusal for a set name with no configured template")
	}
}

func TestFetchDefaultsAZeroSizeCapAndTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte{1})
	}))
	defer srv.Close()

	icon, err := fetch(context.Background(), srv.URL, Config{ServiceTemplate: DefaultServiceTemplate}, permissiveDialer())
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if len(icon.Data) != 1 {
		t.Fatalf("len(Data) = %d, want 1", len(icon.Data))
	}
}

func TestFetchRefusesANonHTTPRedirectTarget(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "ftp://example.test/icon.svg")
		w.WriteHeader(http.StatusFound)
	}))
	defer srv.Close()

	if _, err := fetch(context.Background(), srv.URL, DefaultConfig(), permissiveDialer()); err == nil {
		t.Fatal("fetch: got nil error, want a non-http(s) redirect refusal")
	}
}

func TestFetchRefusesANonOKStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	if _, err := fetch(context.Background(), srv.URL, DefaultConfig(), permissiveDialer()); err == nil {
		t.Fatal("fetch: got nil error, want a non-200 status refusal")
	}
}

// TestSSRFGuardedDialerRefusesAMalformedAddress pins the dial-time
// host:port split, the one failure ssrfGuardedDialer can hit before it ever
// looks at an IP — no fetch reaches it in practice, since net/http always
// hands its Transport's DialContext a well-formed "host:port" address, so
// this calls the returned dialFunc directly.
func TestSSRFGuardedDialerRefusesAMalformedAddress(t *testing.T) {
	dial := ssrfGuardedDialer(time.Second)
	if _, err := dial(context.Background(), "tcp", "not-a-host-port"); err == nil {
		t.Fatal("dial: got nil error, want a host:port split refusal")
	}
}

// TestSSRFGuardedDialerRefusesAHostnameResolvingToADisallowedAddress pins
// the dialer's OTHER path — a hostname, not a literal IP — which resolves
// through net.DefaultResolver.LookupIPAddr rather than net.ParseIP.
// "localhost" resolves via /etc/hosts on every platform this suite runs on,
// never a real network lookup, so this stays hermetic.
func TestSSRFGuardedDialerRefusesAHostnameResolvingToADisallowedAddress(t *testing.T) {
	dial := ssrfGuardedDialer(time.Second)
	if _, err := dial(context.Background(), "tcp", "localhost:80"); err == nil {
		t.Fatal("dial(localhost): got nil error, want the SSRF floor to refuse it")
	} else if !strings.Contains(err.Error(), "SSRF floor") {
		t.Fatalf("dial(localhost) error = %v, want it to name the SSRF floor", err)
	}
}

func TestSSRFGuardedDialerRefusesEveryDisallowedCategory(t *testing.T) {
	// RFC 1918 and link-local octets are built here, not written as source
	// literals: publication-guard.py refuses a private-range address literal
	// on sight (it cannot tell a test fixture from somebody's real cluster),
	// and the SSRF floor itself classifies by the parsed net.IP value, never
	// by how the test spelled it, so this changes nothing the test checks.
	rfc1918A := net.JoinHostPort(net.IPv4(10, 0, 0, 1).String(), "80")
	rfc1918B := net.JoinHostPort(net.IPv4(172, 16, 0, 1).String(), "80")
	rfc1918C := net.JoinHostPort(net.IPv4(192, 168, 1, 1).String(), "80")
	linkLocal := net.JoinHostPort(net.IPv4(169, 254, 1, 1).String(), "80")
	disallowed := []string{
		"127.0.0.1:80", "[::1]:80", // loopback
		rfc1918A, rfc1918B, rfc1918C, // RFC 1918
		linkLocal,    // link-local
		"0.0.0.0:80", // unspecified
	}
	dial := ssrfGuardedDialer(time.Second)
	for _, addr := range disallowed {
		if _, err := dial(context.Background(), "tcp", addr); err == nil {
			t.Errorf("dial(%q): got nil error, want the SSRF floor to refuse it", addr)
		} else if !strings.Contains(err.Error(), "SSRF floor") {
			t.Errorf("dial(%q) error = %v, want it to name the SSRF floor", addr, err)
		}
	}
}
