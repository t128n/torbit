package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const NotEnrolled = "this computer is not enrolled; run: torbit-bridge setup"

// Config is config.json: the enrollment this computer holds with one Orbit
// workspace.
type Config struct {
	Server      string `json:"server"`
	WorkspaceID string `json:"workspace_id"`
	DeviceID    string `json:"device_id"`
	Address     string `json:"address"`
	DeviceName  string `json:"device_name"`
	KeyName     string `json:"key_name"`
	KeyProvider string `json:"key_provider"`
	EnrolledAt  string `json:"enrolled_at"`
}

// OutcomeKind is how a message ended.
type OutcomeKind string

const (
	OutcomeDelivered OutcomeKind = "delivered"
	OutcomeSkipped   OutcomeKind = "skipped"
)

// ItemRecord is one message the sweep saw and resolved.
type ItemRecord struct {
	Outcome  OutcomeKind `json:"outcome"`
	Status   int         `json:"status"`
	At       string      `json:"at"`
	Received *string     `json:"received,omitempty"`
}

// State is state.json: the sweep cursor, the last run, and every message the
// sweep resolved.
type State struct {
	Version   uint32                `json:"version"`
	Cursor    *string               `json:"cursor,omitempty"`
	LastRun   *string               `json:"last_run,omitempty"`
	LastSweep *string               `json:"last_sweep,omitempty"`
	Items     map[string]ItemRecord `json:"items"`
	Pending   []string              `json:"pending"`
}

func newState() State {
	return State{Version: 1, Items: map[string]ItemRecord{}, Pending: []string{}}
}

func overrideHome() string {
	home := strings.TrimSpace(os.Getenv("TORBIT_BRIDGE_HOME"))
	return home
}

func configDir() (string, error) {
	dir := overrideHome()
	if dir == "" {
		if runtime.GOOS == "windows" {
			base := os.Getenv("LOCALAPPDATA")
			if base == "" {
				base = os.Getenv("APPDATA")
			}
			if base == "" {
				return "", fmt.Errorf("cannot determine config directory; set TORBIT_BRIDGE_HOME")
			}
			dir = filepath.Join(base, "Torbit", "Bridge")
		} else {
			base := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME"))
			if base == "" {
				home := os.Getenv("HOME")
				if home != "" {
					base = filepath.Join(home, ".config")
				}
			}
			if base == "" {
				return "", fmt.Errorf("cannot determine config directory; set TORBIT_BRIDGE_HOME")
			}
			dir = filepath.Join(base, "torbit-bridge")
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("create %s: %w", dir, err)
	}
	return dir, nil
}

func dataDir() (string, error) {
	dir := overrideHome()
	if dir == "" {
		if runtime.GOOS == "windows" {
			base := os.Getenv("LOCALAPPDATA")
			if base == "" {
				base = os.Getenv("APPDATA")
			}
			if base == "" {
				return "", fmt.Errorf("cannot determine data directory; set TORBIT_BRIDGE_HOME")
			}
			dir = filepath.Join(base, "Torbit", "Bridge")
		} else {
			base := strings.TrimSpace(os.Getenv("XDG_DATA_HOME"))
			if base == "" {
				home := os.Getenv("HOME")
				if home != "" {
					base = filepath.Join(home, ".local", "share")
				}
			}
			if base == "" {
				return "", fmt.Errorf("cannot determine data directory; set TORBIT_BRIDGE_HOME")
			}
			dir = filepath.Join(base, "torbit-bridge")
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("create %s: %w", dir, err)
	}
	return dir, nil
}

// fmtTime formats a time as the bridge always has: UTC, whole seconds.
func fmtTime(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05Z")
}

func parseTime(raw *string) *time.Time {
	if raw == nil {
		return nil
	}
	s := strings.TrimSpace(*raw)
	if s == "" {
		return nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return nil
	}
	t = t.UTC()
	return &t
}

func readConfigFrom(dir string) (*Config, error) {
	path := filepath.Join(dir, "config.json")
	raw, err := readFileShared(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	var cfg Config
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	return &cfg, nil
}

func readConfig() (*Config, error) {
	dir, err := configDir()
	if err != nil {
		return nil, err
	}
	return readConfigFrom(dir)
}

// writeFileAtomic writes to a temp file next to path and renames it into
// place, so a reader never observes a truncated or partially written file and
// a crash mid-write leaves the previous content intact.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	tmp := fmt.Sprintf("%s.%d.tmp", path, os.Getpid())
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := renameReplacing(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

func writeConfigTo(dir string, cfg *Config) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	path := filepath.Join(dir, "config.json")
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("serialize config: %w", err)
	}
	return writeFileAtomic(path, data, 0o644)
}

func writeConfig(cfg *Config) error {
	dir, err := configDir()
	if err != nil {
		return err
	}
	return writeConfigTo(dir, cfg)
}

func readStateFrom(dir string) (State, error) {
	path := filepath.Join(dir, "state.json")
	raw, err := readFileShared(path)
	if err != nil {
		if os.IsNotExist(err) {
			return newState(), nil
		}
		return State{}, fmt.Errorf("read %s: %w", path, err)
	}
	var st State
	if err := json.Unmarshal(raw, &st); err != nil {
		return State{}, fmt.Errorf("parse %s: %w", path, err)
	}
	if st.Version == 0 {
		st.Version = 1
	}
	if st.Items == nil {
		st.Items = map[string]ItemRecord{}
	}
	if st.Pending == nil {
		st.Pending = []string{}
	}
	return st, nil
}

func readState() (State, error) {
	dir, err := dataDir()
	if err != nil {
		return State{}, err
	}
	return readStateFrom(dir)
}

func writeStateTo(dir string, st *State) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	if st.Items == nil {
		st.Items = map[string]ItemRecord{}
	}
	if st.Pending == nil {
		st.Pending = []string{}
	}
	path := filepath.Join(dir, "state.json")
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("serialize state: %w", err)
	}
	return writeFileAtomic(path, data, 0o644)
}

func updateStateIn(dir string, mutate func(*State)) error {
	st, err := readStateFrom(dir)
	if err != nil {
		return err
	}
	mutate(&st)
	return writeStateTo(dir, &st)
}

func updateState(mutate func(*State)) error {
	dir, err := dataDir()
	if err != nil {
		return err
	}
	return updateStateIn(dir, mutate)
}

func writeState(st *State) error {
	dir, err := dataDir()
	if err != nil {
		return err
	}
	return writeStateTo(dir, st)
}

func formatLogLine(at time.Time, format string, args ...any) string {
	return fmtTime(at) + "  " + fmt.Sprintf(format, args...) + "\n"
}

// appendLogText appends preformatted log lines in one open/write/close so a
// batched sweep does not reopen bridge.log for every message.
func appendLogText(text string) {
	if text == "" {
		return
	}
	dir, err := dataDir()
	if err != nil {
		return
	}
	path := filepath.Join(dir, "bridge.log")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	_, _ = f.WriteString(text)
	_ = f.Close()
}

func logf(format string, args ...any) {
	appendLogText(formatLogLine(time.Now(), format, args...))
}

func readRecentLogs(limit int) []string {
	dir, err := dataDir()
	if err != nil {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(dir, "bridge.log"))
	if err != nil {
		return nil
	}
	text := strings.TrimSuffix(string(raw), "\n")
	if text == "" {
		return []string{}
	}
	lines := strings.Split(text, "\n")
	if limit < 0 {
		limit = 0
	}
	start := len(lines) - limit
	if start < 0 {
		start = 0
	}
	out := make([]string, len(lines)-start)
	copy(out, lines[start:])
	return out
}

// sweepLockMaxAge is how old sweep.lock can get before a new sweep treats it
// as left behind by a crashed process rather than a live one. A held lock
// refreshes its own mtime well inside this window (see keepFresh), so it
// only governs how quickly a crashed holder's lock is reclaimed. Tests
// shrink it (and sweepLockRefreshInterval) to run quickly.
var sweepLockMaxAge = 10 * time.Minute

// sweepLockRefreshInterval is how often a held lock touches its own mtime.
var sweepLockRefreshInterval = sweepLockMaxAge / 4

// sweepLock is an acquired sweep.lock; release it to let another sweep run.
type sweepLock struct {
	path string
	stop chan struct{}
	done chan struct{}
}

// keepFresh touches sweep.lock's mtime periodically so a sweep running
// longer than sweepLockMaxAge is not reclaimed by another process while this
// one is still alive and working.
func (l *sweepLock) keepFresh() {
	defer close(l.done)
	ticker := time.NewTicker(sweepLockRefreshInterval)
	defer ticker.Stop()
	for {
		select {
		case <-l.stop:
			return
		case <-ticker.C:
			now := time.Now()
			_ = os.Chtimes(l.path, now, now)
		}
	}
}

func (l *sweepLock) release() {
	if l == nil {
		return
	}
	close(l.stop)
	<-l.done
	_ = os.Remove(l.path)
}

// acquireSweepLock makes the tray, `run`, and any second tray or run take
// turns sweeping the same data directory: it never blocks, returning
// acquired=false when another live process already holds the lock so the
// caller can skip this sweep instead of waiting for it. A lock older than
// sweepLockMaxAge is reclaimed as left behind by a process that crashed
// mid-sweep.
func acquireSweepLock(dir string) (lock *sweepLock, acquired bool, err error) {
	path := filepath.Join(dir, "sweep.lock")
	for attempt := 0; attempt < 2; attempt++ {
		f, openErr := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if openErr == nil {
			_, _ = fmt.Fprintf(f, "%d\n", os.Getpid())
			_ = f.Close()
			l := &sweepLock{path: path, stop: make(chan struct{}), done: make(chan struct{})}
			go l.keepFresh()
			return l, true, nil
		}
		if !os.IsExist(openErr) {
			return nil, false, fmt.Errorf("create %s: %w", path, openErr)
		}
		info, statErr := os.Stat(path)
		if statErr != nil {
			continue // the lock disappeared between OpenFile and Stat; retry once.
		}
		if time.Since(info.ModTime()) < sweepLockMaxAge {
			return nil, false, nil
		}
		_ = os.Remove(path)
	}
	return nil, false, nil
}

func stringPtr(s string) *string { return &s }
