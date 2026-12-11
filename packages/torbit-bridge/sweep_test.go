package main

import (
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
