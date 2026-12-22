package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

const defaultRepo = "t128n/torbit"

type upgradeOptions struct {
	check   bool
	version *string
	repo    *string
}

type releaseInfo struct {
	tagName      string
	version      string
	assetName    string
	assetURL     string
	checksumsURL string
	sigURL       string
	htmlURL      string
}

type updateCheckOutcome struct {
	kind    updateCheckKind
	current string
	release releaseInfo
}

type updateCheckKind int

const (
	checkUpToDate updateCheckKind = iota
	checkAvailable
	checkOlderTarget
)

type upgradeOutcomeKind int

const (
	upgradeChecked upgradeOutcomeKind = iota
	upgradeAlreadyOnVersion
	upgradeUpgraded
)

type upgradeOutcome struct {
	kind         upgradeOutcomeKind
	check        updateCheckOutcome
	version      string
	from         string
	to           string
	tag          string
	updatedPaths []string
}

type rawAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

type rawRelease struct {
	TagName string     `json:"tag_name"`
	HTMLURL string     `json:"html_url"`
	Assets  []rawAsset `json:"assets"`
}

func validateRepo(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	parts := strings.Split(trimmed, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", fmt.Errorf("invalid --repo %q: expected <owner/name>", trimmed)
	}
	validSeg := func(s string) bool {
		for _, c := range s {
			ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.'
			if !ok {
				return false
			}
		}
		return !strings.Contains(s, "..")
	}
	if !validSeg(parts[0]) || !validSeg(parts[1]) {
		return "", fmt.Errorf("invalid --repo %q: expected <owner/name>", trimmed)
	}
	return parts[0] + "/" + parts[1], nil
}

func normalizeVersionTag(raw string) (string, string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", fmt.Errorf("version must not be empty")
	}
	version := trimmed
	if strings.HasPrefix(version, "torbit-v") {
		version = version[len("torbit-v"):]
	} else if strings.HasPrefix(version, "v") {
		version = version[1:]
	}
	valid := version != "" &&
		!strings.Contains(version, "/") &&
		!strings.Contains(version, "\\") &&
		!strings.Contains(version, "..")
	if valid {
		for _, c := range version {
			ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '-' || c == '+'
			if !ok {
				valid = false
				break
			}
		}
	}
	if !valid {
		return "", "", fmt.Errorf("invalid version %q", trimmed)
	}
	return version, "torbit-v" + version, nil
}

func stripTagPrefix(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "torbit-v") {
		return s[len("torbit-v"):]
	}
	if strings.HasPrefix(s, "v") {
		return s[1:]
	}
	return s
}

// splitSemver separates a version into its dotted numeric core, an optional
// prerelease tag, and the build metadata number after "+" (e.g. the release
// build number in "0.6.0+6"), which compareSemver compares numerically.
func splitSemver(s string) (nums []uint64, pre *string, build uint64) {
	clean := stripTagPrefix(s)
	if i := strings.IndexByte(clean, '+'); i >= 0 {
		build, _ = strconv.ParseUint(clean[i+1:], 10, 64)
		clean = clean[:i]
	}
	if i := strings.IndexByte(clean, '-'); i >= 0 {
		p := clean[i+1:]
		pre = &p
		clean = clean[:i]
	}
	parts := strings.Split(clean, ".")
	nums = make([]uint64, len(parts))
	for i, p := range parts {
		n, _ := strconv.ParseUint(p, 10, 64)
		nums[i] = n
	}
	return nums, pre, build
}

func compareUints(a, b uint64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	default:
		return 0
	}
}

func compareNumericCores(va, vb []uint64) int {
	n := len(va)
	if len(vb) > n {
		n = len(vb)
	}
	for i := 0; i < n; i++ {
		var x, y uint64
		if i < len(va) {
			x = va[i]
		}
		if i < len(vb) {
			y = vb[i]
		}
		if c := compareUints(x, y); c != 0 {
			return c
		}
	}
	return 0
}

func compareSemver(a, b string) int {
	va, pa, ba := splitSemver(a)
	vb, pb, bb := splitSemver(b)
	if c := compareNumericCores(va, vb); c != 0 {
		return c
	}
	switch {
	case pa == nil && pb == nil:
		// No prerelease on either side; the build number below decides it.
	case pa == nil:
		return 1
	case pb == nil:
		return -1
	case *pa != *pb:
		if *pa < *pb {
			return -1
		}
		return 1
	}
	return compareUints(ba, bb)
}

func releaseAPIURL(repo string, version *string) (string, error) {
	repo, err := validateRepo(repo)
	if err != nil {
		return "", err
	}
	if version != nil {
		_, tag, err := normalizeVersionTag(*version)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("https://api.github.com/repos/%s/releases/tags/%s", repo, tag), nil
	}
	return fmt.Sprintf("https://api.github.com/repos/%s/releases/latest", repo), nil
}

func parseReleaseJSON(body string) (releaseInfo, error) {
	var raw rawRelease
	if err := json.Unmarshal([]byte(body), &raw); err != nil {
		return releaseInfo{}, fmt.Errorf("parse GitHub release JSON: %w", err)
	}
	version := stripTagPrefix(raw.TagName)
	if version == "" {
		return releaseInfo{}, fmt.Errorf("GitHub release is missing tag_name")
	}
	assetName := "torbit-bridge-windows-x86_64-" + version + ".exe"
	info := releaseInfo{
		tagName:   raw.TagName,
		version:   version,
		assetName: assetName,
		htmlURL:   raw.HTMLURL,
	}
	for _, a := range raw.Assets {
		switch a.Name {
		case assetName:
			info.assetURL = a.BrowserDownloadURL
		case "SHA256SUMS":
			info.checksumsURL = a.BrowserDownloadURL
		case "SHA256SUMS.sig":
			info.sigURL = a.BrowserDownloadURL
		}
	}
	return info, nil
}

func parseSHA256Sums(content, targetFilename string) (string, error) {
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.SplitN(line, " ", 2)
		if len(parts) != 2 {
			if i := strings.IndexAny(line, "\t"); i >= 0 {
				parts = []string{line[:i], line[i+1:]}
			} else {
				continue
			}
		}
		hash := strings.TrimSpace(parts[0])
		rest := strings.TrimSpace(parts[1])
		if len(hash) != 64 || !isHex(hash) {
			continue
		}
		name := strings.TrimPrefix(rest, "*")
		name = strings.TrimPrefix(name, "./")
		if name == targetFilename || filepath.Base(name) == targetFilename {
			return strings.ToLower(hash), nil
		}
	}
	return "", fmt.Errorf("SHA256SUMS does not contain an entry for %s", targetFilename)
}

func isHex(s string) bool {
	for _, c := range s {
		ok := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if !ok {
			return false
		}
	}
	return true
}

func verifySHA256(data []byte, expectedHex string) error {
	sum := sha256.Sum256(data)
	actual := hex.EncodeToString(sum[:])
	expected := strings.ToLower(strings.TrimSpace(expectedHex))
	if actual != expected {
		return fmt.Errorf("SHA-256 mismatch: expected %s, got %s", expected, actual)
	}
	return nil
}

func replaceExeAt(target string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(target), err)
	}
	tmpPath := target + ".new"
	oldPath := target + ".old"

	if err := os.WriteFile(tmpPath, data, 0o755); err != nil {
		return fmt.Errorf("write %s: %w", tmpPath, err)
	}
	if runtime.GOOS != "windows" {
		_ = os.Chmod(tmpPath, 0o755)
	}

	_, statErr := os.Stat(target)
	hadExisting := statErr == nil
	if hadExisting {
		_ = os.Remove(oldPath)
		if err := os.Rename(target, oldPath); err != nil {
			_ = os.Remove(tmpPath)
			return fmt.Errorf("move existing %s to %s: %w", target, oldPath, err)
		}
	}
	if err := os.Rename(tmpPath, target); err != nil {
		if hadExisting {
			_ = os.Rename(oldPath, target)
		}
		_ = os.Remove(tmpPath)
		return fmt.Errorf("install %s: %w", target, err)
	}
	_ = os.Remove(oldPath)
	return nil
}

// requireSignedRelease rejects a release that has no SHA256SUMS.sig asset.
// Releases before 0.6.0+7 predate release signing and have no signature to
// check; those must be verified and installed by hand.
func requireSignedRelease(release releaseInfo) error {
	if release.sigURL == "" {
		return fmt.Errorf("release %s does not contain SHA256SUMS.sig; releases before 0.6.0+7 are unsigned and must be installed manually", release.tagName)
	}
	return nil
}

func fetchRelease(h *httpClient, repo *string, version *string) (releaseInfo, error) {
	repoName := defaultRepo
	if repo != nil {
		repoName = *repo
	}
	url, err := releaseAPIURL(repoName, version)
	if err != nil {
		return releaseInfo{}, err
	}
	headers := map[string]string{
		"Accept":               "application/vnd.github+json",
		"X-GitHub-Api-Version": "2022-11-28",
	}
	rep := h.request(http.MethodGet, url, headers, "", nil)
	if rep.status == 0 {
		msg := errorText(rep.err)
		if msg == "" {
			msg = "network error"
		}
		return releaseInfo{}, fmt.Errorf("could not reach GitHub (%s)", msg)
	}
	if rep.status == 404 {
		if version != nil {
			return releaseInfo{}, fmt.Errorf("release %s not found in %s", *version, repoName)
		}
		return releaseInfo{}, fmt.Errorf("no releases found in %s", repoName)
	}
	if rep.status != 200 {
		return releaseInfo{}, fmt.Errorf("GitHub API returned HTTP %d", rep.status)
	}
	return parseReleaseJSON(rep.body)
}

func checkForUpdates(h *httpClient, repo *string, version *string) (updateCheckOutcome, error) {
	release, err := fetchRelease(h, repo, version)
	if err != nil {
		return updateCheckOutcome{}, err
	}
	current := Version
	switch compareSemver(release.version, current) {
	case 1:
		return updateCheckOutcome{kind: checkAvailable, current: current, release: release}, nil
	case 0:
		return updateCheckOutcome{kind: checkUpToDate, current: current, release: release}, nil
	default:
		return updateCheckOutcome{kind: checkOlderTarget, current: current, release: release}, nil
	}
}

func runUpgrade(h *httpClient, opts upgradeOptions) (upgradeOutcome, error) {
	check, err := checkForUpdates(h, opts.repo, opts.version)
	if err != nil {
		return upgradeOutcome{}, err
	}
	if opts.check {
		return upgradeOutcome{kind: upgradeChecked, check: check}, nil
	}
	// Without an explicit --version, never install a release older than what
	// is already running: that would silently downgrade on clock/tag oddities.
	if check.kind == checkUpToDate || (check.kind == checkOlderTarget && opts.version == nil) {
		return upgradeOutcome{kind: upgradeAlreadyOnVersion, version: check.current}, nil
	}
	if runtime.GOOS != "windows" {
		return upgradeOutcome{}, fmt.Errorf("self-upgrade is only supported on Windows standalone .exe builds; use --check to inspect releases")
	}
	release := check.release
	if release.assetURL == "" {
		return upgradeOutcome{}, fmt.Errorf("release %s does not contain asset %s", release.tagName, release.assetName)
	}
	if release.checksumsURL == "" {
		return upgradeOutcome{}, fmt.Errorf("release %s does not contain SHA256SUMS", release.tagName)
	}
	if err := requireSignedRelease(release); err != nil {
		return upgradeOutcome{}, err
	}
	sums, err := h.downloadBytes(release.checksumsURL)
	if err != nil {
		return upgradeOutcome{}, err
	}
	sig, err := h.downloadBytes(release.sigURL)
	if err != nil {
		return upgradeOutcome{}, err
	}
	// Verify the publisher's signature over SHA256SUMS before trusting any
	// hash it contains; only then is it safe to parse and use.
	if err := verifyReleaseSignature(sums, sig); err != nil {
		return upgradeOutcome{}, err
	}
	expected, err := parseSHA256Sums(string(sums), release.assetName)
	if err != nil {
		return upgradeOutcome{}, err
	}
	exeBytes, err := h.downloadBytes(release.assetURL)
	if err != nil {
		return upgradeOutcome{}, err
	}
	if err := verifySHA256(exeBytes, expected); err != nil {
		return upgradeOutcome{}, err
	}
	currentExe, err := os.Executable()
	if err != nil {
		return upgradeOutcome{}, fmt.Errorf("locate current exe: %w", err)
	}
	if err := replaceExeAt(currentExe, exeBytes); err != nil {
		return upgradeOutcome{}, err
	}
	updated := []string{currentExe}
	if installed, err := installedExePath(); err == nil {
		if _, statErr := os.Stat(installed); statErr == nil {
			a, _ := filepath.EvalSymlinks(installed)
			b, _ := filepath.EvalSymlinks(currentExe)
			if a != b {
				if err := replaceExeAt(installed, exeBytes); err != nil {
					return upgradeOutcome{}, err
				}
				updated = append(updated, installed)
			}
		}
	}
	from := Version
	logf("upgraded torbit-bridge from %s to %s (%s)", from, release.version, release.tagName)
	return upgradeOutcome{
		kind:         upgradeUpgraded,
		from:         from,
		to:           release.version,
		tag:          release.tagName,
		updatedPaths: updated,
	}, nil
}
