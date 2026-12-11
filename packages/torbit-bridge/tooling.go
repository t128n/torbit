package main

import "strings"

// runeToolingFlags are the agent-tooling flags the Rune-based bridge parsed.
// The Go build uses mygo and has no such flags, so it refuses them fast instead
// of opening the window on a headless machine (the regression that hung CI run
// 48029084099).
var runeToolingFlags = []string{
	"--at", "--chrome", "--clip-out", "--cols", "--cpu-boot",
	"--cpu-boot-threads", "--crop", "--desktop", "--duration", "--every",
	"--first-pixels", "--fps", "--frames", "--font-smoothing", "--help",
	"--hot", "--hot-control", "--html", "--html-template", "--html-widths",
	"--json", "--keys", "--keys-theme", "--list-scenes", "--list-stories",
	"--list-windows", "--max-duration", "--native", "--out", "--playground",
	"--pointer", "--realtime", "--scale", "--scene", "--script",
	"--scroll-bars", "--seekable", "--settle", "--size", "--snap",
	"--snap-on-patch", "--stage-only", "--start", "--strip", "--theme",
	"--trace", "--trace-all", "--tree", "--tree-at", "--until-idle",
	"--variant", "--video", "--video-fps", "--whole-window", "--window",
	"--window-script",
}

func refusedToolingFlag(arg string) (string, bool) {
	name := arg
	if i := strings.IndexByte(arg, '='); i >= 0 {
		name = arg[:i]
	}
	for _, flag := range runeToolingFlags {
		if flag == name {
			return flag, true
		}
	}
	return "", false
}

func refusalMessage(flag string) string {
	return "torbit-bridge: " + flag + " is Rune agent tooling, and this build has none\n" +
		" run `torbit-bridge help` for the bridge commands"
}
