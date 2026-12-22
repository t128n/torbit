//go:build windows

package main

import (
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Win32 error codes os.Rename (MoveFileEx), syscall.CreateFile, and
// SetFileInformationByHandle can surface; see
// https://learn.microsoft.com/windows/win32/debug/system-error-codes.
const (
	errnoAccessDenied     syscall.Errno = 5
	errnoInvalidFunction  syscall.Errno = 1
	errnoNotSupported     syscall.Errno = 50
	errnoInvalidParameter syscall.Errno = 87
	errnoSharingViolation syscall.Errno = 32
)

// fileRenameInfo mirrors the Win32 FILE_RENAME_INFO struct consumed by
// SetFileInformationByHandle(FileRenameInfoEx): a fixed header followed by a
// variable-length UTF-16 file name with no trailing NUL, so a value of this
// type is only ever placed at the start of a buffer sized to fit FileName.
// See https://learn.microsoft.com/windows/win32/api/winbase/ns-winbase-file_rename_info.
type fileRenameInfo struct {
	Flags          uint32
	RootDirectory  windows.Handle
	FileNameLength uint32
	FileName       [1]uint16
}

// renameReplacing replaces newpath with oldpath. It prefers POSIX rename
// semantics (renamePosix), which can replace a target that still has open
// handles as long as those handles were opened with FILE_SHARE_DELETE (as
// readFileShared's are) — unlike os.Rename/MoveFileEx, which fails with
// ERROR_ACCESS_DENIED or ERROR_SHARING_VIOLATION whenever any handle is
// open on the target, share flags notwithstanding. POSIX semantics need
// Windows 10 1709+ and a filesystem that supports them (NTFS does; FAT and
// some network shares don't), so an unsupported result falls back to
// os.Rename for the rest of this call. Either way, a
// transient access-denied/sharing-violation (an external reader without
// FILE_SHARE_DELETE, or a race losing to one) is retried briefly.
func renameReplacing(oldpath, newpath string) error {
	const maxWait = 2 * time.Second
	delay := 10 * time.Millisecond
	deadline := time.Now().Add(maxWait)
	usePosix := true
	for {
		var err error
		if usePosix {
			err = renamePosix(oldpath, newpath)
			if err != nil && isRenamePosixUnsupported(err) {
				usePosix = false
				err = os.Rename(oldpath, newpath)
			}
		} else {
			err = os.Rename(oldpath, newpath)
		}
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

func isRenamePosixUnsupported(err error) bool {
	return errorIsErrno(err, errnoInvalidFunction) ||
		errorIsErrno(err, errnoNotSupported) ||
		errorIsErrno(err, errnoInvalidParameter)
}

// renamePosix replaces newpath with oldpath using
// FILE_RENAME_POSIX_SEMANTICS via SetFileInformationByHandle(FileRenameInfoEx).
func renamePosix(oldpath, newpath string) error {
	absNew, err := filepath.Abs(newpath)
	if err != nil {
		return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: err}
	}
	name16, err := syscall.UTF16FromString(absNew)
	if err != nil {
		return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: err}
	}
	nameLen := len(name16) - 1 // exclude the NUL terminator UTF16FromString adds.

	oldp, err := syscall.UTF16PtrFromString(oldpath)
	if err != nil {
		return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: err}
	}
	h, err := syscall.CreateFile(
		oldp,
		windows.DELETE|syscall.SYNCHRONIZE,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
		nil,
		syscall.OPEN_EXISTING,
		syscall.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: err}
	}
	defer syscall.CloseHandle(h)

	// FileNameLength excludes the NUL, but kernel32 converts FileName from a
	// DOS to an NT path as a NUL-terminated string, so the buffer must carry
	// the terminator; without it the conversion reads past the buffer and the
	// rename fails intermittently with ERROR_INVALID_NAME.
	bufLen := int(unsafe.Offsetof(fileRenameInfo{}.FileName)) + len(name16)*2
	if min := int(unsafe.Sizeof(fileRenameInfo{})); bufLen < min {
		bufLen = min
	}
	buf := make([]byte, bufLen)
	info := (*fileRenameInfo)(unsafe.Pointer(&buf[0]))
	info.Flags = windows.FILE_RENAME_REPLACE_IF_EXISTS | windows.FILE_RENAME_POSIX_SEMANTICS
	info.FileNameLength = uint32(nameLen * 2)
	copy(unsafe.Slice((*uint16)(unsafe.Pointer(&info.FileName[0])), len(name16)), name16)

	if err := windows.SetFileInformationByHandle(windows.Handle(h), windows.FileRenameInfoEx, &buf[0], uint32(bufLen)); err != nil {
		return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: err}
	}
	return nil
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
