//go:build !windows

package main

import "os"

// renameReplacing is os.Rename: on POSIX, rename(2) replaces the destination
// atomically regardless of readers that have it open, so no retry is needed.
func renameReplacing(oldpath, newpath string) error {
	return os.Rename(oldpath, newpath)
}

// readFileShared is os.ReadFile: POSIX readers never conflict with a rename.
func readFileShared(path string) ([]byte, error) {
	return os.ReadFile(path)
}
