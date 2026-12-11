package main

import (
	"fmt"
	"time"
)

var retryDelaysSecs = []int{5, 15, 45}

const (
	cursorOverlapMins = 10
	maxAttempts       = 4
)

type sweepResult struct {
	seen      int
	delivered int
	skipped   int
	pending   int
}

type engine struct {
	http    *httpClient
	cfg     *Config
	signer  *p256Signer
	adapter *mcpOutlookAdapter
}

func newEngine(h *httpClient, cfg *Config, signer *p256Signer, adapter *mcpOutlookAdapter) *engine {
	return &engine{http: h, cfg: cfg, signer: signer, adapter: adapter}
}

func (e *engine) sweep(since time.Time, trackPending bool) (sweepResult, error) {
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
	var unresolved []itemRef
	halted := false

	for _, it := range items {
		if _, ok := known[it.entryID]; ok {
			continue
		}
		if halted {
			unresolved = append(unresolved, it)
			continue
		}

		var last *sendResult
		for attempt := 1; attempt <= maxAttempts; attempt++ {
			r, err := sendItem(e.http, e.cfg, e.signer, it, e.adapter)
			if err != nil {
				return sweepResult{}, err
			}
			last = &r
			if r.outcome != outcomeRetry || attempt >= maxAttempts {
				break
			}
			time.Sleep(time.Duration(retryDelaySecs(attempt)) * time.Second)
		}
		r := *last
		if r.outcome == outcomeRetry {
			halted = true
			unresolved = append(unresolved, it)
			continue
		}

		var rec ItemRecord
		if r.outcome == outcomeDelivered {
			res.delivered++
			rec = ItemRecord{Outcome: OutcomeDelivered, Status: r.status, At: fmtTime(time.Now())}
		} else {
			res.skipped++
			rec = ItemRecord{
				Outcome:  OutcomeSkipped,
				Status:   r.status,
				At:       fmtTime(time.Now()),
				Received: stringPtr(fmtTime(it.receivedTime)),
			}
		}
		if err := updateState(func(s *State) { s.Items[it.entryID] = rec }); err != nil {
			return sweepResult{}, err
		}
		known[it.entryID] = rec
	}

	res.pending = len(unresolved)
	if trackPending {
		cursor, hasCursor := nextCursorFor(unresolved, items)
		now := fmtTime(time.Now())
		ids := make([]string, 0, len(unresolved))
		for _, u := range unresolved {
			ids = append(ids, u.entryID)
		}
		if err := updateState(func(s *State) {
			s.Pending = ids
			s.LastRun = stringPtr(now)
			s.LastSweep = stringPtr(now)
			if hasCursor {
				s.Cursor = stringPtr(fmtTime(cursor))
			}
		}); err != nil {
			return sweepResult{}, err
		}
	}

	logf("sweep: seen %d, delivered %d, skipped %d, pending %d", res.seen, res.delivered, res.skipped, res.pending)
	return res, nil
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
