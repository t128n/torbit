package main

import (
	"crypto/rand"
	"encoding/hex"
	"sort"
	"time"
)

// uuidSimple returns the 32 lowercase hex digits of a random UUIDv4, the key
// name suffix the Rust bridge generated.
func uuidSimple() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return hex.EncodeToString(b[:])
}

// rfc3339Offset formats a time as chrono's to_rfc3339 did, with +00:00 rather
// than Z for UTC.
func rfc3339Offset(t time.Time) string {
	return t.Format("2006-01-02T15:04:05-07:00")
}

func sortItemRefs(items []itemRef) {
	sort.SliceStable(items, func(i, j int) bool {
		return items[i].receivedTime.Before(items[j].receivedTime)
	})
}
