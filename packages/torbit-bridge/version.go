package main

import "runtime"

// Version is the bridge version this binary was built from, including the
// build metadata suffix (e.g. "0.6.0+6"), as `torbit-bridge version` reports
// it and compareSemver compares when checking for updates. Release builds
// override it with -ldflags "-X main.Version=...".
var Version = "0.6.0"

// platformName returns the OS and architecture names the Rust bridge printed, so
// scripts that parse `version` keep working across the rebuild.
func platformName() (string, string) {
	os := runtime.GOOS
	if os == "darwin" {
		os = "macos"
	}
	arch := runtime.GOARCH
	switch arch {
	case "amd64":
		arch = "x86_64"
	case "arm64":
		arch = "aarch64"
	case "386":
		arch = "x86"
	}
	return os, arch
}
