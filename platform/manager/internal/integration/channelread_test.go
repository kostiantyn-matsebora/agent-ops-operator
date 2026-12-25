// POST /command/conversations/read against a real API server (migrated off
// the retired POST /channel/read, design D-f): the field must round-trip off
// the object, which is what catches CRDs that were not re-applied — a pruned
// field answers 200 and changes nothing, so a fake client could not see it.
package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/cmd/manager/httpapi"
	channelsdomain "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/domain"
	channelshandler "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/handler"
)

type readResp struct {
	Results []struct {
		Conversation string `json:"conversation"`
		Channel      string `json:"channel"`
		Outcome      string `json:"outcome"`
		Reason       string `json:"reason"`
	} `json:"results"`
	Marked  int `json:"marked"`
	Skipped int `json:"skipped"`
	Failed  int `json:"failed"`
}

// mkBoundConv creates a conversation already holding a thread on a channel,
// with lastActivity set — the two facts unreadness is derived from.
func mkBoundConv(t *testing.T, name, channel, threadID string, activity time.Time) *agentopsv1alpha1.Conversation {
	t.Helper()
	ctx := context.Background()
	conv := &agentopsv1alpha1.Conversation{}
	conv.Name, conv.Namespace = name, ns
	conv.Spec.ProfileRef = agentopsv1alpha1.ObjectRef{Name: "read-prof"}
	conv.Spec.ChannelRefs = []agentopsv1alpha1.ObjectRef{{Name: channel}}
	if err := k8sClient.Create(ctx, conv); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cleanupConversation(t, name) })
	conv.Status.Threads = []agentopsv1alpha1.ThreadBinding{
		{Channel: channel, ThreadID: threadID, ReadTracked: true},
	}
	at := metav1.NewTime(activity)
	conv.Status.LastActivity = &at
	if err := k8sClient.Status().Update(ctx, conv); err != nil {
		t.Fatal(err)
	}
	return conv
}

// postReadEntries is the command surface itself — POST
// /command/conversations/read (design D-f migrated this off POST
// /channel/read), one entry per (conversation, channel) pair, addressed
// DIRECTLY rather than resolved from a threadId.
func postReadEntries(t *testing.T, srv *httpapi.Server, entries []map[string]any, token string) (int, readResp) {
	t.Helper()
	rec := adapterReq(srv, "POST", "/command/conversations/read",
		map[string]any{"actor": "test-actor", "reads": entries}, token)
	var out readResp
	if rec.Code == 200 {
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode %s: %v", rec.Body.String(), err)
		}
	}
	return rec.Code, out
}

// readSpec is postRead's argument bundle, kept under the argument-limit
// linter (revive) without losing any of its fields.
type readSpec struct {
	Conv    string
	Channel string
	Reads   []map[string]any
	Token   string
}

// postRead is postReadEntries' convenience form for the common case: every
// entry in spec.Reads names the SAME conversation and channel.
func postRead(t *testing.T, srv *httpapi.Server, spec readSpec) (int, readResp) {
	t.Helper()
	entries := make([]map[string]any, len(spec.Reads))
	for i, r := range spec.Reads {
		e := map[string]any{"conversation": spec.Conv, "channel": spec.Channel}
		for k, v := range r {
			e[k] = v
		}
		entries[i] = e
	}
	return postReadEntries(t, srv, entries, spec.Token)
}

func threadOf(t *testing.T, name, channel string) agentopsv1alpha1.ThreadBinding {
	t.Helper()
	var conv agentopsv1alpha1.Conversation
	if err := k8sClient.Get(context.Background(), types.NamespacedName{Namespace: ns, Name: name}, &conv); err != nil {
		t.Fatal(err)
	}
	b := conv.Status.Thread(channel)
	if b == nil {
		t.Fatalf("conversation %s holds no thread on %s", name, channel)
	}
	return *b
}

// The watermark round-trips through the API server, and only the reported
// channel's binding moves.
func TestChannelReadMarksAndIsPerChannel(t *testing.T) {
	mkProfile(t, "read-prof")
	mkChannel(t, "chan-read", "tg-read")
	mkChannel(t, "chan-read2", "tg-read")
	srv := apiServer()

	activity := time.Now().Add(-time.Hour)
	conv := mkBoundConv(t, "conv-read", "chan-read", "77", activity)
	// a second binding on another channel, which must stay untouched
	conv.Status.Threads = append(conv.Status.Threads,
		agentopsv1alpha1.ThreadBinding{Channel: "chan-read2", ThreadID: "88", ReadTracked: true})
	if err := k8sClient.Status().Update(context.Background(), conv); err != nil {
		t.Fatal(err)
	}

	code, out := postRead(t, srv, readSpec{
		Conv: "conv-read", Channel: "chan-read", Reads: []map[string]any{{"readAt": activity.Format(time.RFC3339)}}, Token: testCommandToken,
	})
	if code != 200 || out.Marked != 1 || out.Results[0].Outcome != "marked" {
		t.Fatalf("mark: %d %+v", code, out)
	}

	got := threadOf(t, "conv-read", "chan-read")
	if got.ReadAt == nil || !got.ReadTracked {
		t.Fatalf("watermark did not round-trip off the object: %+v — are the CRDs re-applied?", got)
	}
	if other := threadOf(t, "conv-read", "chan-read2"); other.ReadAt != nil {
		t.Fatalf("reading one channel moved another channel's watermark: %+v", other)
	}
	// unreadness follows: activity == watermark is read, later activity is not
	var fresh agentopsv1alpha1.Conversation
	if err := k8sClient.Get(context.Background(), types.NamespacedName{Namespace: ns, Name: "conv-read"}, &fresh); err != nil {
		t.Fatal(err)
	}
	if fresh.Status.UnreadFor("chan-read", "") {
		t.Fatal("thread read up to its last activity is still unread")
	}
	if !fresh.Status.UnreadFor("chan-read2", "") {
		t.Fatal("a tracked, never-read binding must be unread")
	}
	if fresh.Status.UnreadFor("chan-absent", "") {
		t.Fatal("a channel with no binding must never be unread")
	}
}

// A stale client cannot un-read a thread, and a re-report that would not
// advance writes nothing.
func TestChannelReadIsMonotonic(t *testing.T) {
	mkProfile(t, "read-prof-mono")
	mkChannel(t, "chan-mono", "tg-mono")
	srv := apiServer()
	t2 := time.Now().Add(-time.Minute)
	mkBoundConv(t, "conv-mono", "chan-mono", "10", t2)

	if code, out := postRead(t, srv, readSpec{
		Conv: "conv-mono", Channel: "chan-mono", Reads: []map[string]any{{"readAt": t2.Format(time.RFC3339)}}, Token: testCommandToken,
	}); code != 200 || out.Marked != 1 {
		t.Fatalf("first report: %d %+v", code, out)
	}
	stored := *threadOf(t, "conv-mono", "chan-mono").ReadAt

	// an earlier watermark from a stale view
	code, out := postRead(t, srv, readSpec{
		Conv: "conv-mono", Channel: "chan-mono", Reads: []map[string]any{{"readAt": t2.Add(-30 * time.Minute).Format(time.RFC3339)}}, Token: testCommandToken,
	})
	if code != 200 || out.Skipped != 1 || out.Results[0].Outcome != "skipped" {
		t.Fatalf("stale report must skip: %d %+v", code, out)
	}
	// the same watermark again writes nothing either
	if _, out := postRead(t, srv, readSpec{
		Conv: "conv-mono", Channel: "chan-mono", Reads: []map[string]any{{"readAt": t2.Format(time.RFC3339)}}, Token: testCommandToken,
	}); out.Skipped != 1 {
		t.Fatalf("unchanged watermark must skip: %+v", out)
	}
	if now := threadOf(t, "conv-mono", "chan-mono").ReadAt; now == nil || *now != stored {
		t.Fatalf("watermark moved backwards: %v -> %v", stored, now)
	}
}

// A skewed clock cannot mark the future read: the report is clamped to the
// manager's own now, so activity arriving later is still unread.
func TestChannelReadClampsTheFuture(t *testing.T) {
	mkProfile(t, "read-prof-clamp")
	mkChannel(t, "chan-clamp", "tg-clamp")
	srv := apiServer()
	mkBoundConv(t, "conv-clamp", "chan-clamp", "20", time.Now().Add(-time.Hour))

	future := time.Now().Add(48 * time.Hour)
	if code, out := postRead(t, srv, readSpec{
		Conv: "conv-clamp", Channel: "chan-clamp", Reads: []map[string]any{{"readAt": future.Format(time.RFC3339)}}, Token: testCommandToken,
	}); code != 200 || out.Marked != 1 {
		t.Fatalf("clamped report: %d %+v", code, out)
	}
	got := threadOf(t, "conv-clamp", "chan-clamp")
	if got.ReadAt == nil {
		t.Fatal("clamped report did not write a watermark")
	}
	parsed, ok := agentopsv1alpha1.ParseWatermark(*got.ReadAt)
	if !ok || !parsed.Before(future.Add(-time.Hour)) {
		t.Fatalf("future watermark was not clamped to the manager's clock: %v", got.ReadAt)
	}
}

// A mixed batch is a success with per-entry detail, and one bad entry never
// stops the rest. "ghost" is now a conversation name holding no thread on
// the channel, rather than an unknown threadId — the command surface
// addresses a conversation directly (design D-b), so there is no threadId
// lookup left to fail.
func TestChannelReadMixedBatchAndBounds(t *testing.T) {
	mkProfile(t, "read-prof-batch")
	mkChannel(t, "chan-batch", "tg-batch")
	srv := apiServer()
	at := time.Now().Add(-time.Hour)
	mkBoundConv(t, "conv-batch-a", "chan-batch", "a1", at)
	mkBoundConv(t, "conv-batch-b", "chan-batch", "b1", at)

	// conv-batch-b is already read up to `at`; conv-batch-a is not, and
	// conv-batch-ghost holds no thread on chan-batch at all
	if _, out := postRead(t, srv, readSpec{
		Conv: "conv-batch-b", Channel: "chan-batch", Reads: []map[string]any{{"readAt": at.Format(time.RFC3339)}}, Token: testCommandToken,
	}); out.Marked != 1 {
		t.Fatalf("seed: %+v", out)
	}
	code, out := postReadEntries(t, srv, []map[string]any{
		{"conversation": "conv-batch-a", "channel": "chan-batch", "readAt": at.Format(time.RFC3339)},
		{"conversation": "conv-batch-b", "channel": "chan-batch", "readAt": at.Format(time.RFC3339)},
		{"conversation": "conv-batch-ghost", "channel": "chan-batch", "readAt": at.Format(time.RFC3339)},
	}, testCommandToken)
	if code != 200 {
		t.Fatalf("mixed batch must be a 200: %d", code)
	}
	if out.Marked != 1 || out.Skipped != 1 || out.Failed != 1 {
		t.Fatalf("mixed batch totals: %+v", out)
	}
	byConv := map[string]string{}
	for _, r := range out.Results {
		byConv[r.Conversation] = r.Outcome
		if r.Outcome != "marked" && r.Reason == "" {
			t.Fatalf("%s: %s with no reason", r.Conversation, r.Outcome)
		}
	}
	if byConv["conv-batch-a"] != "marked" || byConv["conv-batch-b"] != "skipped" || byConv["conv-batch-ghost"] != "failed" {
		t.Fatalf("per-entry outcomes: %+v", byConv)
	}
	if threadOf(t, "conv-batch-a", "chan-batch").ReadAt == nil {
		t.Fatal("an unknown conversation in the batch stopped a good entry being marked")
	}

	// empty and oversized batches are refused outright
	if rec := adapterReq(srv, "POST", "/command/conversations/read",
		map[string]any{"actor": "test-actor", "reads": []any{}}, testCommandToken); rec.Code != 400 {
		t.Fatalf("empty batch: %d", rec.Code)
	}
	over := make([]map[string]any, httpapi.MaxReadBatch+1)
	for i := range over {
		over[i] = map[string]any{"conversation": "conv-batch-a", "channel": "chan-batch", "readAt": at.Format(time.RFC3339)}
	}
	if rec := adapterReq(srv, "POST", "/command/conversations/read",
		map[string]any{"actor": "test-actor", "reads": over}, testCommandToken); rec.Code != 400 {
		t.Fatalf("oversized batch: %d", rec.Code)
	}
}

// The command surface's auth (design D-a/D-b): ONE flat CommandToken, no
// per-adapter derivation and no channel-binding check — unlike /channel/*'s
// scoped adapter tokens, any OTHER credential (including the adapter
// master token itself) reaches nothing here.
func TestChannelReadAuthAndScope(t *testing.T) {
	mkProfile(t, "read-prof-auth")
	mkChannel(t, "chan-auth", "tg-auth-read")
	srv := apiServer()
	at := time.Now().Add(-time.Hour)
	mkBoundConv(t, "conv-auth", "chan-auth", "z1", at)
	body := map[string]any{"actor": "test-actor", "reads": []map[string]any{
		{"conversation": "conv-auth", "channel": "chan-auth", "readAt": at.Format(time.RFC3339)},
	}}

	if rec := adapterReq(srv, "POST", "/command/conversations/read", body, ""); rec.Code != 401 {
		t.Fatalf("unauthenticated: %d", rec.Code)
	}
	if rec := adapterReq(srv, "POST", "/command/conversations/read", body, "nonsense"); rec.Code != 401 {
		t.Fatalf("bad token: %d", rec.Code)
	}
	if rec := adapterReq(srv, "POST", "/command/conversations/read", body, testMasterToken); rec.Code != 401 {
		t.Fatalf("the adapter master token must not reach the command surface: %d", rec.Code)
	}
	if threadOf(t, "conv-auth", "chan-auth").ReadAt != nil {
		t.Fatal("a refused report wrote a watermark")
	}
}

// A binding written before the mechanism existed is READ, and the manager
// stamps readTracked on every binding it creates from here on.
func TestUntrackedBindingIsRead(t *testing.T) {
	conv := &agentopsv1alpha1.Conversation{}
	old := metav1.NewTime(time.Now())
	conv.Status.Threads = []agentopsv1alpha1.ThreadBinding{{Channel: "c", ThreadID: "1"}}
	conv.Status.LastActivity = &old
	if conv.Status.UnreadFor("c", "") {
		t.Fatal("a binding predating read tracking must be treated as read")
	}
	conv.Status.Threads[0].ReadTracked = true
	if !conv.Status.UnreadFor("c", "") {
		t.Fatal("a tracked binding with no watermark must be unread")
	}
}

// ---- per-identity overlay -----------------------------------------------------

// readerReadSpec is postReaderRead's argument bundle, same reason as readSpec.
type readerReadSpec struct {
	Conv    string
	Channel string
	Reader  string
	At      time.Time
}

func postReaderRead(t *testing.T, srv *httpapi.Server, spec readerReadSpec) readResp {
	t.Helper()
	e := map[string]any{"readAt": spec.At.Format(time.RFC3339)}
	if spec.Reader != "" {
		e["reader"] = spec.Reader
	}
	code, out := postRead(t, srv, readSpec{
		Conv: spec.Conv, Channel: spec.Channel, Reads: []map[string]any{e}, Token: testCommandToken,
	})
	if code != 200 {
		t.Fatalf("read (%s): %d", spec.Reader, code)
	}
	return out
}

// Two identities hold independent watermarks on ONE thread, and neither touches
// the channel-wide mark — one person reading must not clear a colleague's badge.
func TestReadersAreIndependent(t *testing.T) {
	mkProfile(t, "read-prof-two")
	mkChannel(t, "chan-two", "tg-two")
	srv := apiServer()
	at := time.Now().Add(-time.Hour)
	mkBoundConv(t, "conv-two", "chan-two", "r1", at)

	if out := postReaderRead(t, srv, readerReadSpec{Conv: "conv-two", Channel: "chan-two", Reader: "sha256:alice", At: at}); out.Marked != 1 {
		t.Fatalf("alice: %+v", out)
	}
	got := threadOf(t, "conv-two", "chan-two")
	if len(got.Readers) != 1 || got.Readers[0].Key != "sha256:alice" {
		t.Fatalf("reader entry did not round-trip: %+v — are the CRDs re-applied?", got.Readers)
	}
	if got.ReadAt != nil {
		t.Fatalf("a reader report advanced the CHANNEL-WIDE mark: %v", got.ReadAt)
	}

	var conv agentopsv1alpha1.Conversation
	if err := k8sClient.Get(context.Background(), types.NamespacedName{Namespace: ns, Name: "conv-two"}, &conv); err != nil {
		t.Fatal(err)
	}
	if conv.Status.UnreadFor("chan-two", "sha256:alice") {
		t.Fatal("alice read it; it must not be unread for her")
	}
	if !conv.Status.UnreadFor("chan-two", "sha256:bob") {
		t.Fatal("bob has not read it; it must still be unread for him")
	}

	// bob's report is NOT skipped just because alice is further ahead
	if out := postReaderRead(t, srv, readerReadSpec{Conv: "conv-two", Channel: "chan-two", Reader: "sha256:bob", At: at}); out.Marked != 1 {
		t.Fatalf("bob must be able to mark independently: %+v", out)
	}
	// ...and his own re-report still skips
	if out := postReaderRead(t, srv, readerReadSpec{Conv: "conv-two", Channel: "chan-two", Reader: "sha256:bob", At: at}); out.Skipped != 1 {
		t.Fatalf("bob's unchanged watermark must skip: %+v", out)
	}
}

// A reader with no entry — never reported, or evicted — inherits the
// channel-wide mark rather than being handed a backlog.
func TestUnknownReaderFallsBackToTheChannelMark(t *testing.T) {
	mkProfile(t, "read-prof-fb")
	mkChannel(t, "chan-fb", "tg-fb")
	srv := apiServer()
	at := time.Now().Add(-time.Hour)
	mkBoundConv(t, "conv-fb", "chan-fb", "f1", at)

	// a reader-less report: the channel as a whole has now seen it
	if out := postReaderRead(t, srv, readerReadSpec{Conv: "conv-fb", Channel: "chan-fb", Reader: "", At: at}); out.Marked != 1 {
		t.Fatalf("channel-wide report: %+v", out)
	}
	var conv agentopsv1alpha1.Conversation
	if err := k8sClient.Get(context.Background(), types.NamespacedName{Namespace: ns, Name: "conv-fb"}, &conv); err != nil {
		t.Fatal(err)
	}
	if conv.Status.UnreadFor("chan-fb", "sha256:newcomer") {
		t.Fatal("a reader with no entry must inherit the channel mark, not a backlog")
	}
	// and a report that would not pass the inherited mark is not an advance
	if out := postReaderRead(t, srv, readerReadSpec{Conv: "conv-fb", Channel: "chan-fb", Reader: "sha256:newcomer", At: at.Add(-time.Minute)}); out.Skipped != 1 {
		t.Fatalf("a report behind the inherited mark must skip: %+v", out)
	}
}

// The overlay stays bounded, and the entry that caused the eviction survives it.
func TestReaderListIsBounded(t *testing.T) {
	mkProfile(t, "read-prof-cap")
	mkChannel(t, "chan-readcap", "tg-readcap")
	srv := apiServer()
	at := time.Now().Add(-24 * time.Hour)
	mkBoundConv(t, "conv-readcap", "chan-readcap", "c1", time.Now())

	for i := 0; i < agentopsv1alpha1.MaxReadersPerThread; i++ {
		// ascending watermarks, so reader 0 is the oldest and evicted first
		postReaderRead(t, srv, readerReadSpec{Conv: "conv-readcap", Channel: "chan-readcap", Reader: fmt.Sprintf("sha256:r%02d", i), At: at.Add(time.Duration(i) * time.Minute)})
	}
	if n := len(threadOf(t, "conv-readcap", "chan-readcap").Readers); n != agentopsv1alpha1.MaxReadersPerThread {
		t.Fatalf("want %d readers, got %d", agentopsv1alpha1.MaxReadersPerThread, n)
	}
	postReaderRead(t, srv, readerReadSpec{Conv: "conv-readcap", Channel: "chan-readcap", Reader: "sha256:last", At: at.Add(-time.Hour)})

	got := threadOf(t, "conv-readcap", "chan-readcap")
	if len(got.Readers) != agentopsv1alpha1.MaxReadersPerThread {
		t.Fatalf("overlay grew past its bound: %d", len(got.Readers))
	}
	keys := map[string]bool{}
	for _, r := range got.Readers {
		keys[r.Key] = true
	}
	if !keys["sha256:last"] {
		t.Fatal("the entry that caused the eviction was itself evicted")
	}
	if keys["sha256:r00"] {
		t.Fatal("the oldest watermark was not the one evicted")
	}
}

// The manager cannot tell a hash from a plaintext address, so it refuses the
// one shape that is obviously the latter — for the whole request, because an
// adapter sending identities is a bug to fix, not a data condition.
func TestReaderKeyMustNotBeAnIdentity(t *testing.T) {
	mkProfile(t, "read-prof-pii")
	mkChannel(t, "chan-pii", "tg-pii")
	srv := apiServer()
	at := time.Now().Add(-time.Hour)
	mkBoundConv(t, "conv-pii", "chan-pii", "p1", at)

	rec := adapterReq(srv, "POST", "/command/conversations/read", map[string]any{
		"actor": "test-actor",
		"reads": []map[string]any{
			{"conversation": "conv-pii", "channel": "chan-pii", "readAt": at.Format(time.RFC3339), "reader": "sha256:fine"},
			{"conversation": "conv-pii", "channel": "chan-pii", "readAt": at.Format(time.RFC3339), "reader": "alice@example.com"},
		},
	}, testCommandToken)
	if rec.Code != 400 {
		t.Fatalf("an address as a reader key must be refused: %d %s", rec.Code, rec.Body.String())
	}
	if len(threadOf(t, "conv-pii", "chan-pii").Readers) != 0 {
		t.Fatal("a refused request wrote a reader entry")
	}
}

// A reader may rewind their OWN watermark earlier than it is stored — "mark
// unread" — and the channel-wide mark never moves.
func TestChannelReadRewind(t *testing.T) {
	mkProfile(t, "read-prof-rewind")
	mkChannel(t, "chan-rewind", "tg-rewind")
	srv := apiServer()
	at := time.Now().Add(-time.Hour)
	mkBoundConv(t, "conv-rewind", "chan-rewind", "rw1", at)

	later := at.Add(30 * time.Minute)
	if out := postReaderRead(t, srv, readerReadSpec{Conv: "conv-rewind", Channel: "chan-rewind", Reader: "sha256:rewinder", At: later}); out.Marked != 1 {
		t.Fatalf("seed: %+v", out)
	}
	earlier := at.Add(-10 * time.Minute)
	code, out := postRead(t, srv, readSpec{
		Conv: "conv-rewind", Channel: "chan-rewind", Reads: []map[string]any{
			{"readAt": earlier.Format(time.RFC3339), "reader": "sha256:rewinder", "rewind": true},
		}, Token: testCommandToken,
	})
	if code != 200 || out.Marked != 1 || out.Results[0].Outcome != "marked" {
		t.Fatalf("rewind: %d %+v", code, out)
	}
	got := threadOf(t, "conv-rewind", "chan-rewind")
	var mark *string
	for _, r := range got.Readers {
		if r.Key == "sha256:rewinder" {
			mark = r.ReadAt
		}
	}
	if mark == nil {
		t.Fatal("rewind did not write a watermark")
	}
	parsed, ok := agentopsv1alpha1.ParseWatermark(*mark)
	if !ok || !parsed.Before(later) {
		t.Fatalf("rewind did not move the reader's watermark earlier: %v (was %v)", mark, later)
	}
	if got.ReadAt != nil {
		t.Fatal("a rewind moved the CHANNEL-WIDE mark")
	}

	// unreadness follows: the rewound message counts again for this reader,
	// and only for this reader.
	var fresh agentopsv1alpha1.Conversation
	if err := k8sClient.Get(context.Background(), types.NamespacedName{Namespace: ns, Name: "conv-rewind"}, &fresh); err != nil {
		t.Fatal(err)
	}
	if !fresh.Status.UnreadFor("chan-rewind", "sha256:rewinder") {
		t.Fatal("rewinding a reader's own mark must make the thread unread for them again")
	}
}

// A rewind naming no reader is refused outright: the only watermark it could
// move is the channel-wide one, which a rewind must never touch.
func TestChannelReadRewindRequiresAReader(t *testing.T) {
	mkProfile(t, "read-prof-rewind-nr")
	mkChannel(t, "chan-rewind-nr", "tg-rewind-nr")
	srv := apiServer()
	at := time.Now().Add(-time.Hour)
	mkBoundConv(t, "conv-rewind-nr", "chan-rewind-nr", "rwnr1", at)

	code, out := postRead(t, srv, readSpec{
		Conv: "conv-rewind-nr", Channel: "chan-rewind-nr", Reads: []map[string]any{
			{"readAt": at.Format(time.RFC3339), "rewind": true},
		}, Token: testCommandToken,
	})
	if code != 200 || out.Failed != 1 || out.Results[0].Outcome != "failed" {
		t.Fatalf("a rewind with no reader must be refused: %d %+v", code, out)
	}
	if threadOf(t, "conv-rewind-nr", "chan-rewind-nr").ReadAt != nil {
		t.Fatal("a refused rewind wrote the channel-wide mark")
	}
}

// Regression test for the production defect
// `platform/manager/test/system/lifecycle_test.go`'s `TestConsoleMarkReadThenUnreadRewind`
// found against a real deployed cluster: `ThreadBinding.ReadAt` /
// `ReaderMark.ReadAt` used to be `*metav1.Time`, which the Kubernetes API
// serializes at SECOND granularity — any sub-second component was silently
// dropped on write, so a watermark could never actually cover the message it
// was meant to, in ordinary continuous operation. Both fields are now a plain
// `*string` (RFC3339Nano), and this pins the round-trip at genuine sub-second
// precision against the real envtest API server — every other case in this
// file formats `readAt` with `time.RFC3339` (whole seconds) exclusively, and
// so none of them could ever have caught this regression.
func TestChannelReadPreservesSubSecondPrecision(t *testing.T) {
	mkProfile(t, "read-prof-precision")
	mkChannel(t, "chan-precision", "tg-precision")
	srv := apiServer()
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	mkBoundConv(t, "conv-precision", "chan-precision", "pr1", base)

	// The CHANNEL-WIDE mark, via an ordinary (non-rewind) advance.
	precise := base.Add(time.Hour + 123456789*time.Nanosecond)
	code, out := postRead(t, srv, readSpec{
		Conv: "conv-precision", Channel: "chan-precision", Reads: []map[string]any{
			{"readAt": precise.Format(time.RFC3339Nano)},
		}, Token: testCommandToken,
	})
	if code != 200 || out.Marked != 1 {
		t.Fatalf("ordinary read: %d %+v", code, out)
	}
	got := threadOf(t, "conv-precision", "chan-precision")
	if got.ReadAt == nil {
		t.Fatal("no channel-wide watermark written")
	}
	parsed, ok := agentopsv1alpha1.ParseWatermark(*got.ReadAt)
	if !ok || !parsed.Equal(precise) {
		t.Fatalf("the channel-wide watermark must round-trip at full precision, sent %v stored %v (raw %q)",
			precise, parsed, *got.ReadAt)
	}

	// The READER-SCOPED mark, via a rewind — the exact mechanism
	// `TestConsoleMarkReadThenUnreadRewind` exercises end to end. Pinned here
	// too so a regression to second-granularity storage fails fast, in the
	// envtest suite every pull request runs, rather than only in the manual
	// e2e-live/system pack.
	preciseRewind := base.Add(30*time.Minute + 987654321*time.Nanosecond)
	code, out = postRead(t, srv, readSpec{
		Conv: "conv-precision", Channel: "chan-precision", Reads: []map[string]any{
			{"readAt": preciseRewind.Format(time.RFC3339Nano), "reader": "sha256:precise-reader", "rewind": true},
		}, Token: testCommandToken,
	})
	if code != 200 || out.Marked != 1 {
		t.Fatalf("rewind: %d %+v", code, out)
	}
	got = threadOf(t, "conv-precision", "chan-precision")
	var readerMark *string
	for _, r := range got.Readers {
		if r.Key == "sha256:precise-reader" {
			readerMark = r.ReadAt
		}
	}
	if readerMark == nil {
		t.Fatal("no reader watermark written")
	}
	parsed, ok = agentopsv1alpha1.ParseWatermark(*readerMark)
	if !ok || !parsed.Equal(preciseRewind) {
		t.Fatalf("the reader's rewound watermark must round-trip at full precision, sent %v stored %v (raw %q)",
			preciseRewind, parsed, *readerMark)
	}
}

// The person who STARTED a conversation has seen it: their own watermark is
// stamped at the one moment their thread comes into existence, so it is never
// presented back to them as unread before an answer could exist — and it stays
// unread for everyone else.
func TestOriginReaderIsStampedWhenTheThreadIsCreated(t *testing.T) {
	ctx := context.Background()
	mkProfile(t, "read-prof-origin")
	mkChannel(t, "chan-origin", "tg-origin")
	mkChannel(t, "chan-other", "tg-origin")
	srv := apiServer()

	conv := &agentopsv1alpha1.Conversation{}
	conv.Name, conv.Namespace = "conv-origin", ns
	conv.Spec.ProfileRef = agentopsv1alpha1.ObjectRef{Name: "read-prof-origin"}
	conv.Spec.ChannelRefs = []agentopsv1alpha1.ObjectRef{{Name: "chan-origin"}, {Name: "chan-other"}}
	conv.Spec.Title = "started by somebody"
	// the opaque key the originating surface computed — no identity anywhere
	conv.Spec.OriginReader = &agentopsv1alpha1.OriginReader{Channel: "chan-origin", Key: "sha256:starter"}
	conv.Spec.Inputs = []agentopsv1alpha1.InputItem{{
		ID: "i1", Type: agentopsv1alpha1.InputTask, Payload: "check the nodes",
	}}
	if err := k8sClient.Create(ctx, conv); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cleanupConversation(t, "conv-origin") })

	rc := reconcilerWithOps(srv.Ops)
	if _, err := rc.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Namespace: ns, Name: "conv-origin"}}); err != nil {
		t.Fatal(err)
	}
	// complete every ensure-topic this conversation produced
	for {
		rec := adapterReq(srv, "GET", "/channel/ops?adapter=tg-origin&contract=3&wait=0", nil, "test-adapter-token")
		if rec.Code != 200 {
			break
		}
		var op channelshandler.Op
		_ = json.Unmarshal(rec.Body.Bytes(), &op)
		if op.Kind != channelsdomain.OpEnsureTopic {
			continue
		}
		if rec := adapterReq(srv, "POST", fmt.Sprintf("/channel/ops/%s/done", op.ID),
			channelsdomain.OpResult{ThreadID: "t-" + op.Channel}, "test-adapter-token"); rec.Code != 200 {
			t.Fatalf("done: %d %s", rec.Code, rec.Body.String())
		}
	}

	started := threadOf(t, "conv-origin", "chan-origin")
	if len(started.Readers) != 1 || started.Readers[0].Key != "sha256:starter" || started.Readers[0].ReadAt == nil {
		t.Fatalf("the starter's own watermark was not stamped: %+v", started.Readers)
	}
	if started.ReadAt != nil {
		t.Fatalf("stamping the starter must not move the CHANNEL-WIDE mark: %v", started.ReadAt)
	}
	// the OTHER channel's binding is untouched: keys are per-channel, so a key
	// from one surface means nothing on another
	if other := threadOf(t, "conv-origin", "chan-other"); len(other.Readers) != 0 {
		t.Fatalf("the starter's key leaked onto another channel: %+v", other.Readers)
	}

	var fresh agentopsv1alpha1.Conversation
	if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "conv-origin"}, &fresh); err != nil {
		t.Fatal(err)
	}
	if fresh.Status.UnreadFor("chan-origin", "sha256:starter") {
		t.Fatal("the person who started it must not be shown it as unread")
	}
	if !fresh.Status.UnreadFor("chan-origin", "sha256:colleague") {
		t.Fatal("...but it is genuinely new to everybody else")
	}
}
