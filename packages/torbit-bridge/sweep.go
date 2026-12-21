package main

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

var retryDelaysSecs = []int{5, 15, 45}

const (
	cursorOverlapMins       = 10
	maxAttempts             = 4
	defaultSweepConcurrency = 4
)

type sweepResult struct {
	seen      int
	delivered int
	skipped   int
	pending   int
}

type engine struct {
	http        *httpClient
	cfg         *Config
	signer      *p256Signer
	adapter     outlookAdapter
	concurrency int
	retryDelays []int
	// adapterProvider, when set, resolves the adapter each delivery attempt
	// uses. Production callers wire it to an mcpSession so a client that died
	// since the last attempt is reconnected before a retry instead of reused.
	// Tests leave it nil and every attempt uses adapter as-is.
	adapterProvider func() (outlookAdapter, *mcpError)
}

func newEngine(h *httpClient, cfg *Config, signer *p256Signer, adapter outlookAdapter) *engine {
	return &engine{
		http:        h,
		cfg:         cfg,
		signer:      signer,
		adapter:     adapter,
		concurrency: defaultSweepConcurrency,
	}
}

type sweepLog struct {
	mu  sync.Mutex
	buf strings.Builder
}

func (l *sweepLog) printf(format string, args ...any) {
	line := formatLogLine(time.Now(), format, args...)
	l.mu.Lock()
	l.buf.WriteString(line)
	l.mu.Unlock()
}

func (l *sweepLog) flush() {
	l.mu.Lock()
	text := l.buf.String()
	l.mu.Unlock()
	appendLogText(text)
}

type sweepJob struct {
	index int
	item  itemRef
}

type sweepEventKind int

const (
	sweepRetrying sweepEventKind = iota
	sweepDone
)

type sweepEvent struct {
	kind   sweepEventKind
	index  int
	result sendResult
	err    error
}

type deliverOutcome struct {
	delivered  int
	skipped    int
	unresolved []itemRef
	changed    bool
	fatalErr   error
}

func (e *engine) retryDelay(attempt int) time.Duration {
	if len(e.retryDelays) > 0 {
		idx := attempt - 1
		if idx < 0 {
			idx = 0
		}
		if idx >= len(e.retryDelays) {
			idx = len(e.retryDelays) - 1
		}
		return time.Duration(e.retryDelays[idx]) * time.Second
	}
	return time.Duration(retryDelaySecs(attempt)) * time.Second
}

func (e *engine) sweep(since time.Time, trackPending bool) (sweepResult, error) {
	dir, err := dataDir()
	if err != nil {
		return sweepResult{}, err
	}
	lock, acquired, err := acquireSweepLock(dir)
	if err != nil {
		return sweepResult{}, err
	}
	if !acquired {
		logf("sweep skipped: another sweep is already running")
		return sweepResult{}, nil
	}
	defer lock.release()

	st, err := readState()
	if err != nil {
		return sweepResult{}, err
	}
	known := st.Items

	listed, lerr := e.adapter.list(since)
	if lerr != nil {
		return sweepResult{}, fmt.Errorf("%s", lerr.message)
	}
	items := make([]itemRef, 0, len(listed))
	for _, it := range listed {
		if !it.receivedTime.Before(since) {
			items = append(items, it)
		}
	}

	res := sweepResult{seen: len(items)}
	newItems := make([]itemRef, 0, len(items))
	for _, it := range items {
		if _, ok := known[it.entryID]; !ok {
			newItems = append(newItems, it)
		}
	}

	log := &sweepLog{}
	defer log.flush()

	var out deliverOutcome
	if len(newItems) > 0 {
		out = e.deliverItems(&st, newItems, log)
	}
	res.delivered = out.delivered
	res.skipped = out.skipped
	res.pending = len(out.unresolved)

	if out.fatalErr != nil {
		if out.changed {
			if werr := writeState(&st); werr != nil {
				return sweepResult{}, werr
			}
		}
		return sweepResult{}, out.fatalErr
	}

	if trackPending {
		cursor, hasCursor := nextCursorFor(out.unresolved, items)
		now := fmtTime(time.Now())
		ids := make([]string, 0, len(out.unresolved))
		for _, u := range out.unresolved {
			ids = append(ids, u.entryID)
		}
		st.Pending = ids
		st.LastRun = stringPtr(now)
		st.LastSweep = stringPtr(now)
		if hasCursor {
			st.Cursor = stringPtr(fmtTime(cursor))
		}
	}

	if trackPending || out.changed {
		if err := writeState(&st); err != nil {
			return sweepResult{}, err
		}
	}

	log.printf("sweep: seen %d, delivered %d, skipped %d, pending %d",
		res.seen, res.delivered, res.skipped, res.pending)
	return res, nil
}

// deliverItems sends independent messages through a bounded worker pool. Once
// any item enters a retry backoff, no new items are dispatched until it
// resolves; if it exhausts retries, stop is closed so other retry waits abort
// and every undispatched item remains unresolved. Results mutate st only from
// the coordinator loop, then sweep writes state.json once.
func (e *engine) deliverItems(st *State, pending []itemRef, log *sweepLog) deliverOutcome {
	workers := e.concurrency
	if workers < 1 {
		workers = defaultSweepConcurrency
	}
	if workers > len(pending) {
		workers = len(pending)
	}

	jobs := make(chan sweepJob)
	events := make(chan sweepEvent, workers*4)
	stop := make(chan struct{})
	var stopOnce sync.Once
	closeStop := func() {
		stopOnce.Do(func() { close(stop) })
	}

	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for job := range jobs {
				e.runSweepJob(job, events, stop, log)
			}
		}()
	}

	var out deliverOutcome
	outstanding := 0
	next := 0
	halted := false
	fatal := false
	retrying := map[int]bool{}
	var unresolvedIdx []int

	for {
		canDispatch := !halted && !fatal && len(retrying) == 0 && outstanding < workers && next < len(pending)
		var jobCh chan sweepJob
		var job sweepJob
		if canDispatch {
			jobCh = jobs
			job = sweepJob{index: next, item: pending[next]}
		}
		if !canDispatch && outstanding == 0 {
			if !fatal && halted {
				for ; next < len(pending); next++ {
					unresolvedIdx = append(unresolvedIdx, next)
				}
			}
			break
		}

		select {
		case jobCh <- job:
			next++
			outstanding++
		case ev := <-events:
			switch ev.kind {
			case sweepRetrying:
				retrying[ev.index] = true
			case sweepDone:
				outstanding--
				delete(retrying, ev.index)
				it := pending[ev.index]
				if ev.err != nil {
					if !fatal {
						fatal = true
						out.fatalErr = ev.err
						closeStop()
					}
					continue
				}
				if ev.result.outcome == outcomeRetry {
					if !fatal {
						halted = true
						unresolvedIdx = append(unresolvedIdx, ev.index)
						closeStop()
					}
					continue
				}
				// A permanent failure or a delivery that finished concurrently
				// with a halt is still recorded so it is not sent again.
				recordSweepItem(st, it, ev.result, &out)
			}
		}
	}

	close(jobs)
	wg.Wait()

	if !fatal && len(unresolvedIdx) > 0 {
		sort.Ints(unresolvedIdx)
		out.unresolved = make([]itemRef, 0, len(unresolvedIdx))
		for _, idx := range unresolvedIdx {
			out.unresolved = append(out.unresolved, pending[idx])
		}
	}
	return out
}

// attemptAdapter returns the adapter the next delivery attempt should use,
// re-resolving it through adapterProvider when set so a retry after the MCP
// process died gets a fresh, reconnected client instead of the dead one.
func (e *engine) attemptAdapter() (outlookAdapter, *mcpError) {
	if e.adapterProvider == nil {
		return e.adapter, nil
	}
	return e.adapterProvider()
}

func (e *engine) runSweepJob(job sweepJob, events chan<- sweepEvent, stop <-chan struct{}, log *sweepLog) {
	it := job.item
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		adapter, adapterErr := e.attemptAdapter()
		if adapterErr != nil {
			events <- sweepEvent{kind: sweepDone, index: job.index, err: fmt.Errorf("%s", adapterErr.message)}
			return
		}
		r, err := sendItemWithLog(e.http, e.cfg, e.signer, it, adapter, log.printf)
		if err != nil {
			events <- sweepEvent{kind: sweepDone, index: job.index, err: err}
			return
		}
		if r.outcome != outcomeRetry || attempt >= maxAttempts {
			events <- sweepEvent{kind: sweepDone, index: job.index, result: r}
			return
		}

		select {
		case events <- sweepEvent{kind: sweepRetrying, index: job.index}:
		case <-stop:
			events <- sweepEvent{kind: sweepDone, index: job.index, result: r}
			return
		}

		timer := time.NewTimer(e.retryDelay(attempt))
		select {
		case <-timer.C:
		case <-stop:
			timer.Stop()
			events <- sweepEvent{kind: sweepDone, index: job.index, result: r}
			return
		}
	}
}

func recordSweepItem(st *State, it itemRef, r sendResult, out *deliverOutcome) {
	var rec ItemRecord
	if r.outcome == outcomeDelivered {
		out.delivered++
		rec = ItemRecord{Outcome: OutcomeDelivered, Status: r.status, At: fmtTime(time.Now())}
	} else {
		out.skipped++
		rec = ItemRecord{
			Outcome:  OutcomeSkipped,
			Status:   r.status,
			At:       fmtTime(time.Now()),
			Received: stringPtr(fmtTime(it.receivedTime)),
		}
	}
	st.Items[it.entryID] = rec
	out.changed = true
}

func (e *engine) runOnce() (sweepResult, error) {
	st, err := readState()
	if err != nil {
		return sweepResult{}, err
	}
	since := computeSince(st.Cursor, e.cfg.EnrolledAt, time.Now())
	return e.sweep(since, true)
}

func (e *engine) backfill(since time.Time) (sweepResult, error) {
	return e.sweep(since, false)
}

func (e *engine) close() {
	e.adapter.close()
}

type bridgeStatus struct {
	enrolled    bool
	deviceID    string
	server      string
	address     string
	keyProvider string
	keyPresent  bool
	lastRun     string
	delivered   int
	skipped     int
	pending     int
}

func getStatus() bridgeStatus {
	cfg, err := readConfig()
	if err != nil || cfg == nil {
		return bridgeStatus{}
	}
	st, err := readState()
	if err != nil {
		st = newState()
	}
	keyPresent := false
	if ks, err := openFileKeyStore(); err == nil {
		if _, err := ks.publicKey(cfg.KeyName); err == nil {
			keyPresent = true
		}
	}
	delivered, skipped := 0, 0
	for _, rec := range st.Items {
		switch rec.Outcome {
		case OutcomeDelivered:
			delivered++
		case OutcomeSkipped:
			skipped++
		}
	}
	lastRun := "never"
	if st.LastRun != nil {
		lastRun = *st.LastRun
	}
	return bridgeStatus{
		enrolled:    true,
		deviceID:    cfg.DeviceID,
		server:      cfg.Server,
		address:     cfg.Address,
		keyProvider: cfg.KeyProvider,
		keyPresent:  keyPresent,
		lastRun:     lastRun,
		delivered:   delivered,
		skipped:     skipped,
		pending:     len(st.Pending),
	}
}

func retryDelaySecs(attempt int) int {
	idx := attempt - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(retryDelaysSecs) {
		idx = len(retryDelaysSecs) - 1
	}
	return retryDelaysSecs[idx]
}

func computeSince(cursor *string, enrolledAt string, now time.Time) time.Time {
	if c := parseTime(cursor); c != nil {
		return c.Add(-cursorOverlapMins * time.Minute)
	}
	if t := parseTime(&enrolledAt); t != nil {
		return *t
	}
	return now.Add(-time.Hour)
}

func nextCursorFor(unresolved, items []itemRef) (time.Time, bool) {
	if len(unresolved) > 0 {
		oldest := unresolved[0].receivedTime
		for _, u := range unresolved[1:] {
			if u.receivedTime.Before(oldest) {
				oldest = u.receivedTime
			}
		}
		return oldest, true
	}
	if len(items) == 0 {
		return time.Time{}, false
	}
	newest := items[0].receivedTime
	for _, it := range items[1:] {
		if it.receivedTime.After(newest) {
			newest = it.receivedTime
		}
	}
	return newest, true
}
