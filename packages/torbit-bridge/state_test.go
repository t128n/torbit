package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func tempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("TORBIT_BRIDGE_HOME", dir)
	return dir
}

func TestFmtAndParseTimeRoundTrip(t *testing.T) {
	dt := parseTime(stringPtr("2026-12-04T14:30:00Z"))
	if dt == nil || fmtTime(*dt) != "2026-12-04T14:30:00Z" {
		t.Fatalf("round trip failed: %v", dt)
	}
	if parseTime(nil) != nil {
		t.Fatal("nil time must parse to nil")
	}
	if parseTime(stringPtr("   ")) != nil {
		t.Fatal("blank time must parse to nil")
	}
	if parseTime(stringPtr("not-a-timestamp")) != nil {
		t.Fatal("garbage must parse to nil")
	}
}

func TestConfigRoundTrip(t *testing.T) {
	dir := tempDir(t)
	cfg, err := readConfigFrom(dir)
	if err != nil || cfg != nil {
		t.Fatalf("empty dir: cfg=%v err=%v", cfg, err)
	}

	want := &Config{
		Server:      "https://orbit.example.com",
		WorkspaceID: "ws-1",
		DeviceID:    "dev-1",
		Address:     "inbox@orbit.example.com",
		DeviceName:  "Laptop",
		KeyName:     "Torbit-Bridge-123",
		KeyProvider: "file-p256",
		EnrolledAt:  "2026-12-04T14:00:00Z",
	}
	if err := writeConfigTo(dir, want); err != nil {
		t.Fatal(err)
	}
	got, err := readConfigFrom(dir)
	if err != nil || got == nil {
		t.Fatalf("read back: %v %v", got, err)
	}
	if got.DeviceID != "dev-1" || got.Server != want.Server || got.Address != want.Address {
		t.Fatalf("unexpected config: %+v", got)
	}
}

func TestStateRoundTripAndUpdate(t *testing.T) {
	dir := tempDir(t)
	st, err := readStateFrom(dir)
	if err != nil {
		t.Fatal(err)
	}
	if st.Version != 1 || len(st.Items) != 0 || st.Pending == nil {
		t.Fatalf("unexpected empty state: %+v", st)
	}

	err = updateStateIn(dir, func(st *State) {
		st.Cursor = stringPtr("2026-12-04T14:15:00Z")
		st.LastRun = stringPtr("2026-12-04T14:20:00Z")
		st.Pending = []string{"entry-2"}
		st.Items["entry-1"] = ItemRecord{
			Outcome: OutcomeDelivered,
			Status:  200,
			At:      "2026-12-04T14:15:00Z",
		}
	})
	if err != nil {
		t.Fatal(err)
	}

	got, err := readStateFrom(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got.Cursor == nil || *got.Cursor != "2026-12-04T14:15:00Z" {
		t.Fatalf("cursor: %+v", got.Cursor)
	}
	if len(got.Pending) != 1 || got.Pending[0] != "entry-2" {
		t.Fatalf("pending: %+v", got.Pending)
	}
	if got.Items["entry-1"].Outcome != OutcomeDelivered || got.Items["entry-1"].Status != 200 {
		t.Fatalf("item: %+v", got.Items["entry-1"])
	}
}

func TestStateFileMatchesRustShape(t *testing.T) {
	dir := tempDir(t)
	st := newState()
	st.Items["a"] = ItemRecord{Outcome: OutcomeSkipped, Status: 401, At: "2026-12-04T14:15:00Z", Received: stringPtr("2026-12-04T14:10:00Z")}
	if err := writeStateTo(dir, &st); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"version\": 1,\n  \"items\": {\n    \"a\": {\n      \"outcome\": \"skipped\",\n      \"status\": 401,\n      \"at\": \"2026-12-04T14:15:00Z\",\n      \"received\": \"2026-12-04T14:10:00Z\"\n    }\n  },\n  \"pending\": []\n}"
	if string(raw) != want {
		t.Fatalf("state.json shape changed:\n%s", raw)
	}
}

func TestWriteStateIsAtomicUnderConcurrentReads(t *testing.T) {
	dir := tempDir(t)
	st := newState()
	for i := 0; i < 500; i++ {
		st.Items[fmt.Sprintf("item-%d", i)] = ItemRecord{Outcome: OutcomeDelivered, Status: 200, At: "2026-12-04T10:00:00Z"}
	}
	if err := writeStateTo(dir, &st); err != nil {
		t.Fatal(err)
	}

	stop := make(chan struct{})
	var torn atomic.Bool
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		path := filepath.Join(dir, "state.json")
		for {
			select {
			case <-stop:
				return
			default:
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			var parsed State
			if jsonErr := json.Unmarshal(raw, &parsed); jsonErr != nil {
				torn.Store(true)
				return
			}
		}
	}()

	for i := 0; i < 200; i++ {
		if err := writeStateTo(dir, &st); err != nil {
			t.Fatal(err)
		}
	}
	close(stop)
	wg.Wait()
	if torn.Load() {
		t.Fatal("concurrent reader observed a torn (partially written) state.json")
	}

	matches, _ := filepath.Glob(filepath.Join(dir, "state.json.*.tmp"))
	if len(matches) != 0 {
		t.Fatalf("temp files left behind: %v", matches)
	}
}

func TestLogsKeepLastLines(t *testing.T) {
	tempDir(t)
	logf("one")
	logf("two")
	logf("three")
	lines := readRecentLogs(2)
	if len(lines) != 2 || !containsSuffix(lines[0], "two") || !containsSuffix(lines[1], "three") {
		t.Fatalf("logs: %v", lines)
	}
	if got := readRecentLogs(0); len(got) != 0 {
		t.Fatalf("zero limit must be empty: %v", got)
	}
}

func containsSuffix(s, suffix string) bool {
	return len(s) >= len(suffix) && s[len(s)-len(suffix):] == suffix
}

func TestSweepLogBuffersLinesUntilFlush(t *testing.T) {
	tempDir(t)
	log := &sweepLog{}
	log.printf("first %d", 1)
	log.printf("second")
	if lines := readRecentLogs(10); len(lines) != 0 {
		t.Fatalf("log must stay buffered before flush: %v", lines)
	}
	log.flush()
	lines := readRecentLogs(10)
	if len(lines) != 2 || !containsSuffix(lines[0], "first 1") || !containsSuffix(lines[1], "second") {
		t.Fatalf("logs: %v", lines)
	}
}

func TestComputeSinceUsesEnrolledAtAndOverlap(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	got := computeSince(stringPtr("2026-12-04T11:30:00Z"), "2026-12-01T00:00:00Z", now)
	if fmtTime(got) != "2026-12-04T11:20:00Z" {
		t.Fatalf("overlap: %s", fmtTime(got))
	}
}

func TestAcquireSweepLockIsExclusiveAndReleasable(t *testing.T) {
	dir := t.TempDir()

	lock, acquired, err := acquireSweepLock(dir)
	if err != nil || !acquired {
		t.Fatalf("first acquire: acquired=%v err=%v", acquired, err)
	}

	if _, acquired2, err2 := acquireSweepLock(dir); err2 != nil || acquired2 {
		t.Fatalf("second acquire while held must fail: acquired=%v err=%v", acquired2, err2)
	}

	lock.release()

	lock2, acquired3, err3 := acquireSweepLock(dir)
	if err3 != nil || !acquired3 {
		t.Fatalf("acquire after release must succeed: acquired=%v err=%v", acquired3, err3)
	}
	lock2.release()
}

// TestHelperSweepLockHold is a subprocess, not a real test: run directly it
// no-ops, and TestSweepLockHeldByChildProcessReleasesWhenKilled re-execs the
// test binary with lockHelperDirEnv set so it acquires sweep.lock, announces
// that on stdout, and then blocks until this process kills it.
func TestHelperSweepLockHold(t *testing.T) {
	dir := os.Getenv(lockHelperDirEnv)
	if dir == "" {
		return
	}
	lock, acquired, err := acquireSweepLock(dir)
	if err != nil || !acquired {
		fmt.Fprintf(os.Stderr, "helper acquire: acquired=%v err=%v\n", acquired, err)
		os.Exit(1)
	}
	defer lock.release()
	fmt.Println("locked")
	select {}
}

const lockHelperDirEnv = "TORBIT_TEST_SWEEP_LOCK_HELPER_DIR"

func TestSweepLockHeldByChildProcessReleasesWhenKilled(t *testing.T) {
	dir := t.TempDir()

	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperSweepLockHold$")
	cmd.Env = append(os.Environ(), lockHelperDirEnv+"="+dir)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })

	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "locked" {
		t.Fatalf("child did not report holding the lock: line=%q err=%v", line, err)
	}

	if _, acquired, err := acquireSweepLock(dir); err != nil || acquired {
		t.Fatalf("a lock held by another process must block acquisition: acquired=%v err=%v", acquired, err)
	}

	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()

	deadline := time.Now().Add(5 * time.Second)
	for {
		lock, acquired, err := acquireSweepLock(dir)
		if err != nil {
			t.Fatal(err)
		}
		if acquired {
			lock.release()
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("lock was not released after the holding process was killed")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
