// The module's own backend tests: the kube layouts against envtest's real API
// server, and the nats layouts against an in-process JetStream server. Both
// run the three collections through the foundation's generic conformance suite
// (storetest), so the kinds that left the foundation pass exactly as they did.
package store_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	natsserver "github.com/nats-io/nats-server/v2/server"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state/conformance"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state/kube"
	natsstate "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state/nats"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/store"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/store/storetest"
)

var (
	wwClient client.WithWatch
	testEnv  *envtest.Environment
	scheme   = runtime.NewScheme()

	natsServer *natsserver.Server
	natsConn   *natsstate.Conn
)

// chartDir locates the chart from this package's own working directory,
// internal/signals/store, five levels below the repository root.
func chartDir(parts ...string) string {
	return filepath.Join(append([]string{"..", "..", "..", "..", "..", "chart"}, parts...)...)
}

func TestMain(m *testing.M) {
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(agentopsv1alpha1.AddToScheme(scheme))

	testEnv = &envtest.Environment{CRDDirectoryPaths: []string{chartDir("crds")}, ErrorIfCRDPathMissing: true}
	cfg, err := testEnv.Start()
	if err != nil {
		panic(err)
	}
	if wwClient, err = client.NewWithWatch(cfg, client.Options{Scheme: scheme}); err != nil {
		panic(err)
	}
	if natsServer, err = newNatsServer(); err != nil {
		panic(err)
	}
	if natsConn, err = natsstate.Connect(natsstate.Config{URL: natsServer.ClientURL(), Replicas: 1}); err != nil {
		panic(err)
	}

	code := m.Run()
	natsConn.Close()
	natsServer.Shutdown()
	natsServer.WaitForShutdown()
	_ = testEnv.Stop()
	os.Exit(code)
}

// newNatsServer starts an in-process, single-node JetStream server.
func newNatsServer() (*natsserver.Server, error) {
	dir, err := os.MkdirTemp("", "agentops-signals-store-*")
	if err != nil {
		return nil, fmt.Errorf("MkdirTemp: %w", err)
	}
	srv, err := natsserver.NewServer(&natsserver.Options{
		Host: "127.0.0.1", Port: -1, JetStream: true, StoreDir: dir,
		NoLog: true, NoSigs: true, DisableJetStreamBanner: true,
	})
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, fmt.Errorf("NewServer: %w", err)
	}
	srv.Start()
	if !srv.ReadyForConnections(10 * time.Second) {
		srv.Shutdown()
		_ = os.RemoveAll(dir)
		return nil, errors.New("test nats-server never became ready")
	}
	return srv, nil
}

var nsCounter atomic.Int64

// newNamespace creates a fresh namespace, so a scenario asserting an exact set
// never sees another's records.
func newNamespace(tb testing.TB) string {
	tb.Helper()
	name := fmt.Sprintf("signals-store-%d-%d", os.Getpid(), nsCounter.Add(1))
	ns := &corev1.Namespace{}
	ns.Name = name
	if err := wwClient.Create(context.Background(), ns); err != nil {
		tb.Fatalf("create test namespace %q: %v", name, err)
	}
	return name
}

// openKubeCollections returns a func that opens a fresh, empty, isolated set
// over the kube backend on every call: its own namespace, the one SignalSource
// the Cooldowns and Receipts fixtures write through, a fast sweep, and the
// sweep running for the life of the test.
func openKubeCollections(tb testing.TB, pair func(testing.TB) kernel.Namespaces) func() store.Collections {
	tb.Helper()
	return func() store.Collections {
		ns := pair(tb)
		src := &agentopsv1alpha1.SignalSource{}
		src.Name, src.Namespace = conformance.FixtureSourceName, ns.Control
		src.Spec.Adapter = "cron"
		if err := wwClient.Create(context.Background(), src); err != nil {
			tb.Fatalf("provision fixture SignalSource: %v", err)
		}
		cols, sweep, err := store.OpenKube(wwClient, ns, kube.WithSweepInterval(50*time.Millisecond))
		if err != nil {
			tb.Fatalf("OpenKube: %v", err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		tb.Cleanup(cancel)
		go sweep.Run(ctx)
		return cols
	}
}

func equalPair(tb testing.TB) kernel.Namespaces {
	tb.Helper()
	n := newNamespace(tb)
	return kernel.Namespaces{Control: n, Conversations: n}
}

// splitPair is two genuinely distinct namespaces: the module's collections open
// in Control, wherever Conversations lives.
func splitPair(tb testing.TB) kernel.Namespaces {
	tb.Helper()
	return kernel.Namespaces{Control: newNamespace(tb), Conversations: newNamespace(tb)}
}

var natsScope atomic.Int64

// openNatsCollections opens a fresh, empty, isolated set over the nats backend
// on every call: a brand-new scope and a fast sweep.
func openNatsCollections(tb testing.TB) func() store.Collections {
	tb.Helper()
	return func() store.Collections {
		scope := fmt.Sprintf("signalsstore%d_%d", os.Getpid(), natsScope.Add(1))
		b, err := natsstate.OpenStores(context.Background(), natsConn, scope, natsstate.WithSweepInterval(50*time.Millisecond))
		if err != nil {
			tb.Fatalf("OpenStores: %v", err)
		}
		tb.Cleanup(b.Close)
		cols, err := store.OpenNats(context.Background(), b)
		if err != nil {
			tb.Fatalf("OpenNats: %v", err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		tb.Cleanup(cancel)
		go b.Run(ctx)
		return cols
	}
}

func TestCollectionsConformOnTheKubeBackend(t *testing.T) {
	storetest.Run(t, openKubeCollections(t, equalPair))
}

// The module's collections open in the control namespace and read the same
// with a distinct conversations namespace (split-conversation-namespace).
func TestCollectionsConformOnTheKubeBackendWithSplitNamespaces(t *testing.T) {
	storetest.Run(t, openKubeCollections(t, splitPair))
}

func TestCollectionsConformOnTheNatsBackend(t *testing.T) {
	storetest.Run(t, openNatsCollections(t))
}

func BenchmarkKubeCollections(b *testing.B) { storetest.Bench(b, openKubeCollections(b, equalPair)) }

func BenchmarkNatsCollections(b *testing.B) { storetest.Bench(b, openNatsCollections(b)) }
