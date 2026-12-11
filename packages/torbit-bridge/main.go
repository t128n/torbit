// Command torbit-bridge delivers Outlook mail to Orbit through msoutlook-mcp,
// with a Go CLI and a mygo native desktop UI.
package main

import (
	"fmt"
	"os"
)

func main() {
	args := os.Args[1:]
	if len(args) > 0 && isCLICommand(args[0]) {
		os.Exit(runCLI(args))
	}
	// Refuse Rune's agent-tooling flags fast, as release builds did, instead of
	// starting the UI on a headless machine.
	for _, arg := range args {
		if flag, ok := refusedToolingFlag(arg); ok {
			fmt.Fprintln(os.Stderr, refusalMessage(flag))
			os.Exit(2)
		}
	}
	runUI()
}
