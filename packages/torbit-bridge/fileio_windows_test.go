//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestErrorIsErrnoUnwrapsWrappedErrors(t *testing.T) {
	wrapped := &os.LinkError{Op: "rename", Old: "a", New: "b", Err: errnoSharingViolation}
	if !errorIsErrno(wrapped, errnoSharingViolation) {
		t.Fatal("must find the sharing violation through the LinkError wrapper")
	}
	if errorIsErrno(wrapped, errnoAccessDenied) {
		t.Fatal("must not match a different errno")
	}
	if errorIsErrno(fmt.Errorf("plain"), errnoAccessDenied) {
		t.Fatal("a non-errno error must not match")
	}
}

// openExclusive opens path the way os.OpenFile does: without
// FILE_SHARE_DELETE, so it reproduces the handle that made renameReplacing's
// target fail in production.
func openExclusive(t *testing.T, path string) syscall.Handle {
	t.Helper()
	pathp, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := syscall.CreateFile(pathp, syscall.GENERIC_READ, syscall.FILE_SHARE_READ, nil,
		syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestRenameReplacingRetriesPastATransientSharingViolation(t *testing.T) {
	dir := t.TempDir()
	oldPath := filepath.Join(dir, "state.json.tmp")
	target := filepath.Join(dir, "state.json")
	if err := os.WriteFile(target, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(oldPath, []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}

	handle := openExclusive(t, target)
	done := make(chan struct{})
	go func() {
		time.Sleep(50 * time.Millisecond)
		_ = syscall.CloseHandle(handle)
		close(done)
	}()

	if err := renameReplacing(oldPath, target); err != nil {
		t.Fatalf("renameReplacing must retry past the held handle: %v", err)
	}
	<-done

	got, err := os.ReadFile(target)
	if err != nil || string(got) != "new" {
		t.Fatalf("target: %q %v", got, err)
	}
}

func TestRenameReplacingSucceedsImmediatelyWhileASharedDeleteReaderIsOpen(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	if err := os.WriteFile(path, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}

	// The same share mode readFileShared opens with: a reader using it must
	// never conflict with a concurrent rename, so renameReplacing's retry
	// loop isn't even needed against our own readers, only external ones.
	pathp, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := syscall.CreateFile(pathp, syscall.GENERIC_READ,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE, nil,
		syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.CloseHandle(h)

	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if err := renameReplacing(tmp, path); err != nil {
		t.Fatalf("rename must succeed while a FILE_SHARE_DELETE reader is open: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 200*time.Millisecond {
		t.Fatalf("rename should not have needed to retry: took %s", elapsed)
	}
}

func TestReadFileSharedReadsAndClosesPromptly(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	if err := os.WriteFile(path, []byte(`{"version":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := readFileShared(path)
	if err != nil || string(got) != `{"version":1}` {
		t.Fatalf("read: %q %v", got, err)
	}
	// readFileShared must not leave its handle open: a rename right after
	// must succeed without retrying.
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(`{"version":2}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := renameReplacing(tmp, path); err != nil {
		t.Fatalf("rename right after a readFileShared call must succeed: %v", err)
	}
}

// The rename buffer must NUL-terminate FileName: kernel32 reads it as a C
// string, so a missing terminator fails intermittently with ERROR_INVALID_NAME
// depending on the bytes after the buffer. Many renames across path lengths
// make that flake show up reliably.
func TestRenamePosixManyPathLengths(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < 400; i++ {
		name := filepath.Join(dir, strings.Repeat("s", 1+i%60)+".json")
		tmp := name + ".tmp"
		if err := os.WriteFile(tmp, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := renamePosix(tmp, name); err != nil && !isRenamePosixUnsupported(err) {
			t.Fatalf("rename %d (%d chars): %v", i, len(name), err)
		}
	}
}
