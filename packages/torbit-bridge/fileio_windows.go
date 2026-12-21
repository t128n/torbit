//go:build windows

package main

import (
	"io"
	"os"
	"syscall"
	"time"
)

// Win32 error codes os.Rename (MoveFileEx) and syscall.CreateFile can
// surface; see https://learn.microsoft.com/windows/win32/debug/system-error-codes.
const (
	errnoAccessDenied     syscall.Errno = 5
	errnoSharingViolation syscall.Errno = 32
)

// renameReplacing replaces newpath with oldpath, retrying briefly when the
// target is transiently open by a concurrent reader. os.Rename maps to
// MoveFileEx, which fails with ERROR_ACCESS_DENIED or ERROR_SHARING_VIOLATION
// while another handle has newpath open without FILE_SHARE_DELETE (as
// os.ReadFile's handle does); readFileShared below avoids that for our own
// readers, but this also protects against external viewers of state.json.
func renameReplacing(oldpath, newpath string) error {
	const maxWait = 2 * time.Second
	delay := 10 * time.Millisecond
	deadline := time.Now().Add(maxWait)
	for {
		err := os.Rename(oldpath, newpath)
		if err == nil {
			return nil
		}
		transient := errorIsErrno(err, errnoAccessDenied) || errorIsErrno(err, errnoSharingViolation)
		if !transient || time.Now().After(deadline) {
			return err
		}
		time.Sleep(delay)
		if delay < 200*time.Millisecond {
			delay *= 2
		}
	}
}

func errorIsErrno(err error, errno syscall.Errno) bool {
	for err != nil {
		if e, ok := err.(syscall.Errno); ok {
			return e == errno
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}

// readFileShared reads path like os.ReadFile, but opens it with
// FILE_SHARE_DELETE so a concurrent renameReplacing never conflicts with
// this read in the first place.
func readFileShared(path string) ([]byte, error) {
	pathp, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	h, err := syscall.CreateFile(
		pathp,
		syscall.GENERIC_READ,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
		nil,
		syscall.OPEN_EXISTING,
		syscall.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	f := os.NewFile(uintptr(h), path)
	defer f.Close()
	return io.ReadAll(f)
}
