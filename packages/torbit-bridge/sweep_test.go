package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestComputeSinceAppliesOverlapOrFallsBack(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	if got := fmtTime(computeSince(stringPtr("2026-12-04T11:30:00Z"), "2026-12-01T00:00:00Z", now)); got != "2026-12-04T11:20:00Z" {
		t.Fatalf("with cursor: %s", got)
	}
	if got := fmtTime(computeSince(nil, "2026-12-04T08:00:00Z", now)); got != "2026-12-04T08:00:00Z" {
		t.Fatalf("from enrollment: %s", got)
	}
	if got := fmtTime(computeSince(stringPtr("bad"), "bad", now)); got != "2026-12-04T11:00:00Z" {
		t.Fatalf("fallback: %s", got)
	}
}

func TestRetryDelayClampsToSchedule(t *testing.T) {
	want := []int{5, 15, 45, 45}
	for i, w := range want {
		if got := retryDelaySecs(i + 1); got != w {
			t.Fatalf("attempt %d: %d != %d", i+1, got, w)
		}
	}
}

func TestNextCursorPicksMinUnresolvedOrMaxItems(t *testing.T) {
	t1 := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(5 * time.Minute)
	t3 := t1.Add(10 * time.Minute)
	items := []itemRef{
		{entryID: "1", receivedTime: t1},
		{entryID: "2", receivedTime: t2},
		{entryID: "3", receivedTime: t3},
	}
	if got, ok := nextCursorFor(nil, items); !ok || !got.Equal(t3) {
		t.Fatalf("max items: %v %v", got, ok)
	}
	if got, ok := nextCursorFor([]itemRef{items[2], items[1]}, items); !ok || !got.Equal(t2) {
		t.Fatalf("min unresolved: %v %v", got, ok)
	}
	if _, ok := nextCursorFor(nil, nil); ok {
		t.Fatal("no items must have no cursor")
	}
}

type fakeAdapter struct {
	items  []itemRef
	mu     sync.Mutex
	reads  map[string]int
	delays map[string]time.Duration
}

func newFakeAdapter(items []itemRef) *fakeAdapter {
	return &fakeAdapter{items: items, reads: map[string]int{}}
}

func (a *fakeAdapter) list(since time.Time) ([]itemRef, *mcpError) {
	out := make([]itemRef, 0, len(a.items))
	for _, it := range a.items {
		if !it.receivedTime.Before(since) {
			out = append(out, it)
		}
	}
	return out, nil
}

func (a *fakeAdapter) read(entryID string) (*item, *readError) {
	a.mu.Lock()
	a.reads[entryID]++
	delay := a.delays[entryID]
	a.mu.Unlock()
	if delay > 0 {
		time.Sleep(delay)
	}
	return &item{
		entryID:      entryID,
		receivedTime: time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC),
		subject:      entryID,
		body:         "body",
	}, nil
}

func (a *fakeAdapter) readCount(entryID string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.reads[entryID]
}

func (a *fakeAdapter) close() {}

func fakeItems(ids ...string) []itemRef {
	base := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	items := make([]itemRef, 0, len(ids))
	for i, id := range ids {
		items = append(items, itemRef{
			entryID:      id,
			receivedTime: base.Add(time.Duration(i) * time.Minute),
		})
	}
	return items
}

func entryIDFromMIME(body []byte, ids []string) string {
	text := string(body)
	for _, id := range ids {
		if strings.Contains(text, "Subject: "+id+"\r\n") {
			return id
		}
	}
	return ""
}

func TestSweepDeliversConcurrentlyWithinBound(t *testing.T) {
	tempDir(t)
	_, signer, _ := testSigner(t)
	h, _ := newHTTPClient()
	ids := []string{"item-0", "item-1", "item-2", "item-3", "item-4", "item-5", "item-6", "item-7"}
	adapter := newFakeAdapter(fakeItems(ids...))

	var active atomic.Int64
	var maxActive atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		cur := active.Add(1)
		for {
			old := maxActive.Load()
			if cur <= old || maxActive.CompareAndSwap(old, cur) {
				break
			}
		}
		time.Sleep(40 * time.Millisecond)
		active.Add(-1)
		w.WriteHeader(200)
	}))
	defer server.Close()

	eng := newEngine(h, &Config{Server: server.URL, DeviceID: "dev-1"}, signer, adapter)
	eng.concurrency = 3
	res, err := eng.sweep(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), true)
	if err != nil {
		t.Fatal(err)
	}
	if res.seen != 8 || res.delivered != 8 || res.skipped != 0 || res.pending != 0 {
		t.Fatalf("result: %+v", res)
	}
	if got := maxActive.Load(); got < 2 || got > 3 {
		t.Fatalf("max concurrent deliveries = %d, want 2..3", got)
	}
	state, err := readState()
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Items) != 8 || len(state.Pending) != 0 || state.LastRun == nil {
		t.Fatalf("state after sweep: %+v", state)
	}
}

func TestSweepRetryHaltPausesLaterItemsAndKeepsCursor(t *testing.T) {
	tempDir(t)
	_, signer, _ := testSigner(t)
	h, _ := newHTTPClient()
	ids := []string{"item-0", "item-1", "item-2", "item-3", "item-4"}
	items := fakeItems(ids...)
	adapter := newFakeAdapter(items)
	adapter.delays = map[string]time.Duration{"item-0": 120 * time.Millisecond}

	var mu sync.Mutex
	requests := map[string]int{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		id := entryIDFromMIME(body, ids)
		mu.Lock()
		requests[id]++
		mu.Unlock()
		if id == "item-1" {
			w.WriteHeader(500)
			return
		}
		w.WriteHeader(200)
	}))
	defer server.Close()

	eng := newEngine(h, &Config{Server: server.URL, DeviceID: "dev-1"}, signer, adapter)
	eng.concurrency = 2
	eng.retryDelays = []int{0, 0, 0}
	res, err := eng.sweep(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), true)
	if err != nil {
		t.Fatal(err)
	}
	if res.seen != 5 || res.delivered != 1 || res.skipped != 0 || res.pending != 4 {
		t.Fatalf("result: %+v", res)
	}
	mu.Lock()
	gotRequests := map[string]int{}
	for k, v := range requests {
		gotRequests[k] = v
	}
	mu.Unlock()
	if gotRequests["item-0"] != 1 || gotRequests["item-1"] != maxAttempts {
		t.Fatalf("requests: %+v", gotRequests)
	}
	for _, id := range []string{"item-2", "item-3", "item-4"} {
		if gotRequests[id] != 0 || adapter.readCount(id) != 0 {
			t.Fatalf("%s should have waited: requests=%d reads=%d", id, gotRequests[id], adapter.readCount(id))
		}
	}
	if adapter.readCount("item-1") != maxAttempts {
		t.Fatalf("item-1 reads = %d", adapter.readCount("item-1"))
	}

	state, err := readState()
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Items) != 1 || state.Items["item-0"].Outcome != OutcomeDelivered {
		t.Fatalf("items: %+v", state.Items)
	}
	wantPending := []string{"item-1", "item-2", "item-3", "item-4"}
	if len(state.Pending) != len(wantPending) {
		t.Fatalf("pending: %+v", state.Pending)
	}
	for i, id := range wantPending {
		if state.Pending[i] != id {
			t.Fatalf("pending: %+v", state.Pending)
		}
	}
	wantCursor := fmtTime(items[1].receivedTime)
	if state.Cursor == nil || *state.Cursor != wantCursor {
		t.Fatalf("cursor = %v, want %s", state.Cursor, wantCursor)
	}
	if state.LastRun == nil || state.LastSweep == nil {
		t.Fatalf("last run/sweep not recorded: %+v", state)
	}
}

func TestSweepContinuesAfterTransientRetrySucceeds(t *testing.T) {
	tempDir(t)
	_, signer, _ := testSigner(t)
	h, _ := newHTTPClient()
	ids := []string{"item-0", "item-1", "item-2"}
	adapter := newFakeAdapter(fakeItems(ids...))

	var mu sync.Mutex
	requests := map[string]int{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		id := entryIDFromMIME(body, ids)
		mu.Lock()
		requests[id]++
		attempt := requests[id]
		mu.Unlock()
		if id == "item-0" && attempt == 1 {
			w.WriteHeader(503)
			return
		}
		w.WriteHeader(200)
	}))
	defer server.Close()

	eng := newEngine(h, &Config{Server: server.URL, DeviceID: "dev-1"}, signer, adapter)
	eng.concurrency = 2
	eng.retryDelays = []int{0}
	res, err := eng.sweep(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), true)
	if err != nil {
		t.Fatal(err)
	}
	if res.seen != 3 || res.delivered != 3 || res.skipped != 0 || res.pending != 0 {
		t.Fatalf("result: %+v", res)
	}
	mu.Lock()
	defer mu.Unlock()
	if requests["item-0"] != 2 || requests["item-1"] != 1 || requests["item-2"] != 1 {
		t.Fatalf("requests: %+v", requests)
	}
}

func TestSweepAbortsWithoutSkippingOnNonRevoked401(t *testing.T) {
	tempDir(t)
	_, signer, _ := testSigner(t)
	h, _ := newHTTPClient()
	ids := []string{"item-0", "item-1"}
	adapter := newFakeAdapter(fakeItems(ids...))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		w.WriteHeader(401)
		_, _ = w.Write([]byte(`{"error":"bad_signature"}`))
	}))
	defer server.Close()

	eng := newEngine(h, &Config{Server: server.URL, DeviceID: "dev-1"}, signer, adapter)
	_, err := eng.sweep(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), true)
	if err == nil {
		t.Fatal("expected the sweep to abort with an error")
	}
	if !strings.Contains(err.Error(), "clock skew") {
		t.Fatalf("error should mention clock skew: %v", err)
	}

	state, serr := readState()
	if serr != nil {
		t.Fatal(serr)
	}
	if len(state.Items) != 0 {
		t.Fatalf("no item must be recorded as permanently skipped: %+v", state.Items)
	}
	if len(state.Pending) != 0 {
		t.Fatalf("pending must be untouched by an aborted sweep: %+v", state.Pending)
	}
}

func TestSweepSkipsWhenAnotherSweepHoldsTheLock(t *testing.T) {
	dir := tempDir(t)
	if err := os.WriteFile(filepath.Join(dir, "sweep.lock"), []byte("999999\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, signer, _ := testSigner(t)
	h, _ := newHTTPClient()
	adapter := newFakeAdapter(fakeItems("item-0"))
	eng := newEngine(h, &Config{Server: "https://example.invalid", DeviceID: "dev-1"}, signer, adapter)

	res, err := eng.sweep(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), true)
	if err != nil {
		t.Fatal(err)
	}
	if res.seen != 0 || res.delivered != 0 {
		t.Fatalf("a locked sweep must be skipped, not run: %+v", res)
	}
	if adapter.readCount("item-0") != 0 {
		t.Fatal("a locked sweep must not touch mail")
	}
}

func TestSweepLockRefreshSurvivesLongerThanMaxAge(t *testing.T) {
	dir := tempDir(t)
	origMaxAge, origInterval := sweepLockMaxAge, sweepLockRefreshInterval
	// Wide margins: a loaded CI runner can delay the refresh goroutine by tens
	// of milliseconds, which made a 40ms max age flaky on macOS.
	sweepLockMaxAge = 500 * time.Millisecond
	sweepLockRefreshInterval = 20 * time.Millisecond
	defer func() { sweepLockMaxAge, sweepLockRefreshInterval = origMaxAge, origInterval }()

	lock, acquired, err := acquireSweepLock(dir)
	if err != nil || !acquired {
		t.Fatalf("first acquire: acquired=%v err=%v", acquired, err)
	}
	defer lock.release()

	// Outlast sweepLockMaxAge several times over while the lock keeps itself
	// fresh in the background.
	time.Sleep(sweepLockMaxAge * 3)

	if _, acquired2, err2 := acquireSweepLock(dir); err2 != nil || acquired2 {
		t.Fatalf("a long sweep's lock must not be reclaimed while it is being refreshed: acquired=%v err=%v", acquired2, err2)
	}
}

func TestSweepReclaimsAStaleLock(t *testing.T) {
	dir := tempDir(t)
	lockPath := filepath.Join(dir, "sweep.lock")
	if err := os.WriteFile(lockPath, []byte("1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * sweepLockMaxAge)
	if err := os.Chtimes(lockPath, old, old); err != nil {
		t.Fatal(err)
	}
	_, signer, _ := testSigner(t)
	h, _ := newHTTPClient()
	adapter := newFakeAdapter(fakeItems("item-0"))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		w.WriteHeader(200)
	}))
	defer server.Close()
	eng := newEngine(h, &Config{Server: server.URL, DeviceID: "dev-1"}, signer, adapter)

	res, err := eng.sweep(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), true)
	if err != nil {
		t.Fatal(err)
	}
	if res.seen != 1 || res.delivered != 1 {
		t.Fatalf("a stale lock must be reclaimed and the sweep must run: %+v", res)
	}
	if _, statErr := os.Stat(lockPath); !os.IsNotExist(statErr) {
		t.Fatal("the lock must be released after the sweep")
	}
}

func TestBackfillRecordsDeliveriesWithoutChangingSweepPosition(t *testing.T) {
	dir := tempDir(t)
	_, signer, _ := testSigner(t)
	h, _ := newHTTPClient()
	items := fakeItems("known", "new-1", "new-2")
	initial := newState()
	initial.Cursor = stringPtr("2026-12-04T09:00:00Z")
	initial.LastRun = stringPtr("2026-12-04T09:05:00Z")
	initial.LastSweep = stringPtr("2026-12-04T09:06:00Z")
	initial.Pending = []string{"pending-old"}
	initial.Items["known"] = ItemRecord{
		Outcome: OutcomeDelivered,
		Status:  200,
		At:      "2026-12-04T09:00:00Z",
	}
	if err := writeStateTo(dir, &initial); err != nil {
		t.Fatal(err)
	}
	adapter := newFakeAdapter(items)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		w.WriteHeader(200)
	}))
	defer server.Close()

	eng := newEngine(h, &Config{Server: server.URL, DeviceID: "dev-1"}, signer, adapter)
	res, err := eng.backfill(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if res.seen != 3 || res.delivered != 2 || res.skipped != 0 || res.pending != 0 {
		t.Fatalf("result: %+v", res)
	}
	if adapter.readCount("known") != 0 {
		t.Fatal("known item must not be sent again")
	}
	state, err := readState()
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Items) != 3 {
		t.Fatalf("items: %+v", state.Items)
	}
	if state.Cursor == nil || *state.Cursor != "2026-12-04T09:00:00Z" ||
		state.LastRun == nil || *state.LastRun != "2026-12-04T09:05:00Z" ||
		state.LastSweep == nil || *state.LastSweep != "2026-12-04T09:06:00Z" ||
		len(state.Pending) != 1 || state.Pending[0] != "pending-old" {
		t.Fatalf("backfill changed sweep position: %+v", state)
	}
}
