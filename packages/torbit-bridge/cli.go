package main

import (
	"bufio"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func isCLICommand(arg string) bool {
	switch arg {
	case "setup", "install", "uninstall", "upgrade", "doctor", "status",
		"run", "backfill", "revoke", "logs", "version", "help",
		"-h", "--help", "-v", "--version":
		return true
	}
	return false
}

func usage() {
	version, _ := platformName()
	_ = version
	fmt.Printf("torbit-bridge %s - Outlook to Torbit/Orbit mail bridge (Go + mygo + msoutlook-mcp)\n\n", Version)
	fmt.Print("Usage: torbit-bridge [command] [flags]\n\n")
	fmt.Print("Run with no command to launch the Torbit Bridge desktop UI.\n\n")
	fmt.Println("Commands:")
	fmt.Println("  setup      Enroll this PC with Orbit and verify msoutlook-mcp")
	fmt.Println("  install    Copy torbit-bridge to ~/.local/share/bin and register auto-start")
	fmt.Println("  uninstall  Remove auto-start registration and ~/.local/share/bin/torbit-bridge")
	fmt.Println("  upgrade    Check for or install a torbit-bridge release from GitHub")
	fmt.Println("  doctor     Check msoutlook-mcp, Outlook auth, enrollment, key, Orbit, and clock")
	fmt.Println("  status     Show device, key, last run, and delivery counts")
	fmt.Println("  run        Deliver mail in the foreground on an interval")
	fmt.Println("  backfill   Deliver inbox mail received since a date, once")
	fmt.Println("  revoke     Revoke this device in Orbit and delete local key and data")
	fmt.Println("  logs       Show recent bridge.log lines")
	fmt.Println("  version    Print the version")
}

func prompt(label string) (string, error) {
	fmt.Printf("%s: ", label)
	if err := os.Stdout.Sync(); err != nil {
		// A terminal that cannot sync is not an error worth failing over.
	}
	reader := bufio.NewReader(os.Stdin)
	line, err := reader.ReadString('\n')
	if err != nil && line == "" {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

func flagVal(args []string, name string) (string, bool) {
	key := "--" + name
	for i, a := range args {
		if a == key {
			if i+1 < len(args) {
				return args[i+1], true
			}
			return "", false
		}
		if strings.HasPrefix(a, key+"=") {
			return strings.TrimPrefix(a, key+"="), true
		}
	}
	return "", false
}

func hasFlag(args []string, name string) bool {
	key := "--" + name
	for _, a := range args {
		if a == key {
			return true
		}
	}
	return false
}

func envNonEmpty(name string) string {
	return strings.TrimSpace(os.Getenv(name))
}

func resolveCredential(args []string) (credential, error) {
	if tok, ok := flagVal(args, "api-token"); ok && strings.TrimSpace(tok) != "" {
		return credential{kind: credentialAPI, value: strings.TrimSpace(tok)}, nil
	}
	if tok := envNonEmpty("TORBIT_API_TOKEN"); tok != "" {
		return credential{kind: credentialAPI, value: tok}, nil
	}
	if tok, ok := flagVal(args, "session-token"); ok && strings.TrimSpace(tok) != "" {
		return credential{kind: credentialSession, value: strings.TrimSpace(tok)}, nil
	}
	if tok := envNonEmpty("TORBIT_SESSION_TOKEN"); tok != "" {
		return credential{kind: credentialSession, value: tok}, nil
	}
	val, err := prompt("Orbit session token (__Host-orbit_session)")
	if err != nil {
		return credential{}, err
	}
	if val == "" {
		return credential{}, fmt.Errorf("no credential provided")
	}
	return credential{kind: credentialSession, value: val}, nil
}

func runCLI(args []string) int {
	if len(args) == 0 {
		usage()
		return 0
	}
	cmd := args[0]
	rest := args[1:]

	switch cmd {
	case "help", "-h", "--help":
		usage()
		return 0
	case "version", "-v", "--version":
		if hasFlag(rest, "short") {
			fmt.Println(Version)
		} else {
			goos, arch := platformName()
			fmt.Printf("torbit-bridge %s (%s/%s)\n", Version, goos, arch)
		}
		return 0
	case "install":
		dest, err := installSelf()
		if err != nil {
			fmt.Fprintf(os.Stderr, "torbit-bridge: %v\n", err)
			return 1
		}
		fmt.Printf("Installed to %s and registered auto-start.\n", dest)
		return 0
	case "uninstall":
		if err := uninstallSelf(); err != nil {
			fmt.Fprintf(os.Stderr, "torbit-bridge: %v\n", err)
			return 1
		}
		fmt.Println("Uninstalled auto-start registration and binary.")
		return 0
	case "status":
		st := getStatus()
		if !st.enrolled {
			fmt.Println("Not enrolled. Run: torbit-bridge setup")
			return 0
		}
		fmt.Printf("Device:    %s\n", st.deviceID)
		fmt.Printf("Server:    %s\n", st.server)
		fmt.Printf("Address:   %s\n", st.address)
		keyState := "present"
		if !st.keyPresent {
			keyState = "MISSING; enroll again"
		}
		fmt.Printf("Key:       %s (%s)\n", st.keyProvider, keyState)
		fmt.Printf("Last run:  %s\n", st.lastRun)
		fmt.Printf("Delivered: %d   Skipped: %d   Pending: %d\n", st.delivered, st.skipped, st.pending)
		fmt.Printf("Version:   %s\n", Version)
		return 0
	case "logs":
		n := 40
		if raw, ok := flagVal(rest, "n"); ok {
			if parsed, err := parsePositiveInt(raw); err == nil {
				n = parsed
			}
		}
		lines := readRecentLogs(n)
		if len(lines) == 0 {
			fmt.Fprintln(os.Stderr, "no log entries yet")
			return 1
		}
		for _, l := range lines {
			fmt.Println(l)
		}
		return 0
	}

	h, err := newHTTPClient()
	if err != nil {
		fmt.Fprintf(os.Stderr, "torbit-bridge: %v\n", err)
		return 1
	}
	return runAsyncCLI(h, cmd, rest)
}

func runAsyncCLI(h *httpClient, cmd string, args []string) int {
	switch cmd {
	case "doctor":
		goos, arch := platformName()
		fmt.Printf("torbit-bridge %s on %s/%s\n\n", Version, goos, arch)
		checks := diagnose(h)
		for _, c := range checks {
			tag := " ok "
			switch c.level {
			case checkWarn:
				tag = "warn"
			case checkFail:
				tag = "fail"
			}
			fmt.Printf("[%s] %-16s %s\n", tag, c.name, c.detail)
			if c.hint != "" {
				fmt.Printf("       -> %s\n", c.hint)
			}
		}
		if worst(checks) == checkFail {
			return 1
		}
		return 0

	case "setup":
		var err error
		server, ok := flagVal(args, "server")
		if !ok {
			server, err = prompt("Orbit server URL (https://...)")
			if err != nil {
				fmt.Fprintf(os.Stderr, "torbit-bridge: %v\n", err)
				return 1
			}
		}
		workspace, ok := flagVal(args, "workspace")
		if !ok {
			workspace, err = prompt("Workspace id")
			if err != nil {
				fmt.Fprintf(os.Stderr, "torbit-bridge: %v\n", err)
				return 1
			}
		}
		cred, err := resolveCredential(args)
		if err != nil {
			fmt.Fprintf(os.Stderr, "torbit-bridge: %v\n", err)
			return 1
		}
		keys, err := openFileKeyStore()
		if err != nil {
			fmt.Fprintf(os.Stderr, "torbit-bridge: %v\n", err)
			return 1
		}
		var name *string
		if raw, ok := flagVal(args, "name"); ok {
			name = &raw
		}
		cfg, err := enroll(h, keys, server, workspace, name, cred, hasFlag(args, "force"))
		if err != nil {
			fmt.Fprintf(os.Stderr, "torbit-bridge: %v\n", err)
			return 1
		}
		fmt.Printf("Enrolled. Device %s delivers to %s (key: %s).\n", cfg.DeviceID, cfg.Address, cfg.KeyProvider)
		return 0

	case "revoke":
		localOnly := hasFlag(args, "local-only")
		var cred *credential
		if !localOnly {
			c, err := resolveCredential(args)
			if err != nil {
				fmt.Fprintf(os.Stderr, "torbit-bridge: %v\n", err)
				return 1
			}
			cred = &c
		}
		keys, err := openFileKeyStore()
		if err != nil {
			fmt.Fprintf(os.Stderr, "torbit-bridge: %v\n", err)
			return 1
		}
		if err := revoke(h, keys, cred, localOnly); err != nil {
			fmt.Fprintf(os.Stderr, "torbit-bridge: %v\n", err)
			return 1
		}
		fmt.Println("Device revoked. Local key, config, and state removed.")
		return 0

	case "run":
		interval := 60
		if raw, ok := flagVal(args, "interval"); ok {
			if parsed, err := parsePositiveInt(raw); err == nil {
				interval = parsed
			}
		}
		if interval < 5 {
			interval = 5
		}
		once := hasFlag(args, "once")
		cfg, err := readConfig()
		if err != nil {
			fmt.Fprintf(os.Stderr, "torbit-bridge: %v\n", err)
			return 1
		}
		if cfg == nil {
			fmt.Fprintf(os.Stderr, "torbit-bridge: %s\n", NotEnrolled)
			return 1
		}
		ks, err := openFileKeyStore()
		if err != nil {
			fmt.Fprintf(os.Stderr, "torbit-bridge: %v\n", err)
			return 1
		}
		signer, err := ks.open(cfg.KeyName)
		if err != nil {
			fmt.Fprintf(os.Stderr, "torbit-bridge: %v\n", err)
			return 1
		}
		sess := newMCPSession(120 * time.Second)
		defer sess.shutdown()
		runSweep := func() (sweepResult, error) {
			adapter, mcpErr := sess.adapter()
			if mcpErr != nil {
				return sweepResult{}, fmt.Errorf("%s", mcpErr.message)
			}
			eng := newEngine(h, cfg, signer, adapter)
			eng.adapterProvider = func() (outlookAdapter, *mcpError) { return sess.adapter() }
			res, err := eng.runOnce()
			if err != nil || !adapter.client.alive() {
				sess.drop(adapter.client)
			}
			return res, err
		}
		if once {
			r, err := runSweep()
			if err != nil {
				fmt.Fprintf(os.Stderr, "torbit-bridge: %v\n", err)
				return 1
			}
			fmt.Printf("seen %d, delivered %d, skipped %d, pending %d\n", r.seen, r.delivered, r.skipped, r.pending)
			return 0
		}
		signals := make(chan os.Signal, 1)
		signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
		defer signal.Stop(signals)
		for {
			r, err := runSweep()
			if err != nil {
				logf("sweep failed: %v", err)
			} else {
				fmt.Printf("sweep: seen %d, delivered %d, skipped %d, pending %d\n", r.seen, r.delivered, r.skipped, r.pending)
			}
			select {
			case <-time.After(time.Duration(interval) * time.Second):
			case <-signals:
				return 0
			}
		}

	case "upgrade":
		opts := upgradeOptions{check: hasFlag(args, "check")}
		if raw, ok := flagVal(args, "version"); ok {
			opts.version = &raw
		}
		if raw, ok := flagVal(args, "repo"); ok {
			opts.repo = &raw
		}
		out, err := runUpgrade(h, opts)
		if err != nil {
			fmt.Fprintf(os.Stderr, "torbit-bridge: %v\n", err)
			return 1
		}
		switch out.kind {
		case upgradeChecked:
			switch out.check.kind {
			case checkUpToDate:
				fmt.Printf("torbit-bridge %s is up to date (%s).\n", out.check.current, out.check.release.tagName)
			case checkAvailable:
				fmt.Printf("Update available: %s -> %s (%s)\n", out.check.current, out.check.release.version, out.check.release.tagName)
				if out.check.release.htmlURL != "" {
					fmt.Printf("Release: %s\n", out.check.release.htmlURL)
				}
			case checkOlderTarget:
				fmt.Printf("Target release %s (%s) is older than current %s.\n", out.check.release.version, out.check.release.tagName, out.check.current)
			}
		case upgradeAlreadyOnVersion:
			fmt.Printf("torbit-bridge %s is already up to date.\n", out.version)
		case upgradeUpgraded:
			fmt.Printf("Upgraded torbit-bridge from %s to %s (%s).\n", out.from, out.to, out.tag)
			for _, p := range out.updatedPaths {
				fmt.Printf("Updated: %s\n", p)
			}
		}
		return 0

	case "backfill":
		raw, ok := flagVal(args, "since")
		if !ok {
			fmt.Fprintln(os.Stderr, "torbit-bridge: backfill requires --since <RFC3339 timestamp>")
			return 2
		}
		since, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			fmt.Fprintln(os.Stderr, "torbit-bridge: invalid --since timestamp")
			return 2
		}
		cfg, err := readConfig()
		if err != nil {
			fmt.Fprintf(os.Stderr, "torbit-bridge: %v\n", err)
			return 1
		}
		if cfg == nil {
			fmt.Fprintf(os.Stderr, "torbit-bridge: %s\n", NotEnrolled)
			return 1
		}
		ks, err := openFileKeyStore()
		if err != nil {
			fmt.Fprintf(os.Stderr, "torbit-bridge: %v\n", err)
			return 1
		}
		signer, err := ks.open(cfg.KeyName)
		if err != nil {
			fmt.Fprintf(os.Stderr, "torbit-bridge: %v\n", err)
			return 1
		}
		adapter, mcpErr := connectMCP(120 * time.Second)
		if mcpErr != nil {
			fmt.Fprintf(os.Stderr, "torbit-bridge: %s\n", mcpErr.message)
			return 1
		}
		eng := newEngine(h, cfg, signer, adapter)
		r, sweepErr := eng.backfill(since.UTC())
		eng.close()
		if sweepErr != nil {
			fmt.Fprintf(os.Stderr, "torbit-bridge: %v\n", sweepErr)
			return 1
		}
		fmt.Printf("backfill: seen %d, delivered %d, skipped %d, pending %d\n", r.seen, r.delivered, r.skipped, r.pending)
		return 0
	}

	fmt.Fprintf(os.Stderr, "torbit-bridge: unknown command %q\n", cmd)
	usage()
	return 2
}

func parsePositiveInt(raw string) (int, error) {
	n, err := strconv.ParseUint(strings.TrimSpace(raw), 10, 31)
	if err != nil {
		return 0, err
	}
	return int(n), nil
}
