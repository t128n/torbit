package main

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type checkLevel int

const (
	checkOK checkLevel = iota
	checkWarn
	checkFail
)

type doctorCheck struct {
	name   string
	level  checkLevel
	detail string
	hint   string
}

func worst(check []doctorCheck) checkLevel {
	out := checkOK
	for _, c := range check {
		if c.level == checkFail {
			return checkFail
		}
		if c.level == checkWarn {
			out = checkWarn
		}
	}
	return out
}

func diagnose(h *httpClient) []doctorCheck {
	return diagnoseWithHealth(h, readMCPHealth())
}

func diagnoseWithHealth(h *httpClient, mcp mcpHealth) []doctorCheck {
	var out []doctorCheck
	add := func(name string, level checkLevel, detail, hint string) {
		out = append(out, doctorCheck{name: name, level: level, detail: detail, hint: hint})
	}

	if !mcp.available {
		detail := mcp.err
		if detail == "" {
			detail = "not available"
		}
		add(mcpName, checkFail, detail,
			"Install msoutlook-mcp >= 0.3.0 (mise use -g github:t128n/msoutlook-mcp), then run: msoutlook login")
	} else {
		ver := mcp.version
		if ver == "" {
			ver = "unknown"
		}
		if meetsFloor(mcp.version) {
			add(mcpName, checkOK, "v"+ver+" (stdio MCP)", "")
		} else {
			add(mcpName, checkFail, fmt.Sprintf("v%s is older than required %s", ver, mcpMinVersion),
				"Update msoutlook-mcp: mise use -g github:t128n/msoutlook-mcp@latest")
		}
		switch {
		case mcp.authStatus == authAuthenticated:
			add("Outlook auth", checkOK, "Authenticated", "")
		case mcp.authStatus == authNeedsRefresh && mcp.sessionPresent:
			add("Outlook auth", checkWarn, "Token needs refresh (session present)",
				"Refreshes automatically on next call, or run: msoutlook login")
		default:
			add("Outlook auth", checkFail, "Not authenticated ("+mcp.authStatus.label()+")", "Run: msoutlook login")
		}
	}

	dir, err := dataDir()
	if err != nil {
		add("Bridge folder", checkFail, err.Error(), "Set TORBIT_BRIDGE_HOME to a writable directory.")
		return out
	}
	probe := filepath.Join(dir, ".doctor")
	if err := os.WriteFile(probe, []byte("x"), 0o644); err == nil {
		_ = os.Remove(probe)
		add("Bridge folder", checkOK, dir, "")
	} else {
		add("Bridge folder", checkFail, dir+": "+err.Error(), "Make the folder writable.")
	}

	cfg, err := readConfig()
	if err != nil {
		add("Enrollment", checkFail, err.Error(), "Delete damaged config.json and run: torbit-bridge setup --force")
		return out
	}
	if cfg == nil {
		add("Enrollment", checkFail, "this computer is not enrolled", "Run: torbit-bridge setup")
		return out
	}
	add("Enrollment", checkOK, fmt.Sprintf("device %s delivers to %s", cfg.DeviceID, cfg.Address), "")

	if urlErr := assertServerURL(cfg.Server); urlErr != nil {
		add("Server URL", checkFail, cfg.Server+": "+urlErr.Error(), "Enroll again with https URL.")
	}

	keys, keyErr := openFileKeyStore()
	if keyErr != nil {
		add("Signing key", checkFail, keyErr.Error(), "Check bridge folder permissions.")
	} else if spki, pubErr := keys.publicKey(cfg.KeyName); pubErr != nil {
		add("Signing key", checkFail, fmt.Sprintf("%s missing: %v", cfg.KeyName, pubErr), "Run: torbit-bridge setup --force")
	} else if signer, openErr := keys.open(cfg.KeyName); openErr != nil {
		add("Signing key", checkFail, fmt.Sprintf("%s missing: %v", cfg.KeyName, openErr), "Run: torbit-bridge setup --force")
	} else {
		msg := []byte("torbit-bridge doctor")
		sig := signer.sign(msg)
		if verifyP1363(spki, msg, sig) {
			add("Signing key", checkOK, cfg.KeyProvider+", signs and verifies", "")
		} else {
			add("Signing key", checkFail, "signature verification failed", "Run: torbit-bridge setup --force")
		}
	}

	liveURL := strings.TrimRight(cfg.Server, "/") + "/health/live"
	res := h.request(http.MethodGet, liveURL, map[string]string{}, "", nil)
	if res.status == 0 {
		add("Orbit server", checkFail, fmt.Sprintf("%s unreachable: %s", cfg.Server, errorText(res.err)), "Check server URL and network.")
	} else if res.status != 200 {
		add("Orbit server", checkWarn, fmt.Sprintf("%s answered %d on /health/live", cfg.Server, res.status), "Check Orbit service health.")
	} else {
		add("Orbit server", checkOK, cfg.Server+" is reachable", "")
	}
	if res.date != nil {
		skew := int64(time.Since(*res.date).Seconds())
		if skew < 0 {
			skew = -skew
		}
		if skew > 240 {
			add("System clock", checkFail, fmt.Sprintf("%ds off from Orbit", skew),
				"Sync system clock (signatures reject >300s skew).")
		} else {
			add("System clock", checkOK, fmt.Sprintf("skew %ds", skew), "")
		}
	}

	if st, err := readState(); err == nil {
		skipped := 0
		for _, rec := range st.Items {
			if rec.Outcome == OutcomeSkipped {
				skipped++
			}
		}
		delivered := len(st.Items) - skipped
		if skipped > 0 {
			add("Delivery", checkWarn, fmt.Sprintf("%d skipped, %d pending", skipped, len(st.Pending)), "See bridge.log.")
		} else if len(st.Pending) > 0 {
			add("Delivery", checkWarn, fmt.Sprintf("%d item(s) waiting to retry", len(st.Pending)), "Next sweep will retry.")
		} else {
			add("Delivery", checkOK, fmt.Sprintf("no items waiting; %d delivered", delivered), "")
		}

		if last := parseTime(st.LastRun); last != nil {
			age := int64(time.Since(*last).Seconds())
			if age < 0 {
				age = 0
			}
			if age > 1800 {
				add("Last run", checkWarn, fmt.Sprintf("%ds ago", age), "Start the bridge: torbit-bridge run")
			} else {
				add("Last run", checkOK, fmt.Sprintf("%ds ago", age), "")
			}
		} else {
			add("Last run", checkWarn, "never", "Start the bridge: torbit-bridge run")
		}
	}

	return out
}
