package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCompareSemverOrdersVersionsAndPrereleases(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"0.5.2", "0.5.1", 1},
		{"0.5.10", "0.5.2", 1},
		{"torbit-v0.5.1", "0.5.1", 0},
		{"v0.5.1", "0.5.2", -1},
		{"0.5.2-rc.1", "0.5.2", -1},
		{"0.5.2-rc.2", "0.5.2-rc.1", 1},
	}
	for _, c := range cases {
		if got := compareSemver(c.a, c.b); got != c.want {
			t.Fatalf("compareSemver(%q,%q)=%d want %d", c.a, c.b, got, c.want)
		}
	}
}

func TestNormalizeVersionTag(t *testing.T) {
	for input, want := range map[string]string{"0.5.2": "0.5.2", "v0.5.2": "0.5.2", "torbit-v0.5.2": "0.5.2"} {
		version, tag, err := normalizeVersionTag(input)
		if err != nil || version != want || tag != "torbit-v"+want {
			t.Fatalf("%q: %q %q %v", input, version, tag, err)
		}
	}
	for _, bad := range []string{"", "../0.5.2", "0.5.2/bad"} {
		if _, _, err := normalizeVersionTag(bad); err == nil {
			t.Fatalf("%q must fail", bad)
		}
	}
}

func TestValidateRepo(t *testing.T) {
	if got, err := validateRepo(" t128n/torbit "); err != nil || got != "t128n/torbit" {
		t.Fatalf("valid: %q %v", got, err)
	}
	for _, bad := range []string{"torbit", "a/b/c", "/torbit", "t128n/"} {
		if _, err := validateRepo(bad); err == nil {
			t.Fatalf("%q must fail", bad)
		}
	}
}

func TestReleaseAPIURL(t *testing.T) {
	got, err := releaseAPIURL("t128n/torbit", nil)
	if err != nil || got != "https://api.github.com/repos/t128n/torbit/releases/latest" {
		t.Fatalf("latest: %q %v", got, err)
	}
	got, err = releaseAPIURL("t128n/torbit", stringPtr("0.5.2"))
	if err != nil || got != "https://api.github.com/repos/t128n/torbit/releases/tags/torbit-v0.5.2" {
		t.Fatalf("tag: %q %v", got, err)
	}
}

func TestParseReleaseJSON(t *testing.T) {
	info, err := parseReleaseJSON(`{
		"tag_name": "torbit-v0.5.2",
		"html_url": "https://github.com/t128n/torbit/releases/tag/torbit-v0.5.2",
		"assets": [
			{"name": "torbit-bridge-windows-x86_64-0.5.2.exe", "browser_download_url": "https://example.com/exe"},
			{"name": "SHA256SUMS", "browser_download_url": "https://example.com/sums"}
		]
	}`)
	if err != nil {
		t.Fatal(err)
	}
	if info.version != "0.5.2" || info.tagName != "torbit-v0.5.2" ||
		info.assetName != "torbit-bridge-windows-x86_64-0.5.2.exe" ||
		info.assetURL != "https://example.com/exe" || info.checksumsURL != "https://example.com/sums" {
		t.Fatalf("release: %+v", info)
	}
}

func TestParseSHA256SumsHandlesFormats(t *testing.T) {
	hash := strings.Repeat("a", 64)
	upper := strings.Repeat("B", 64)
	sums := "# comment\n" + hash + "  torbit-bridge-windows-x86_64-0.5.2.exe\n" + upper + " *./other-file.zip\n"
	if got, err := parseSHA256Sums(sums, "torbit-bridge-windows-x86_64-0.5.2.exe"); err != nil || got != hash {
		t.Fatalf("exact: %q %v", got, err)
	}
	if got, err := parseSHA256Sums(sums, "other-file.zip"); err != nil || got != strings.ToLower(upper) {
		t.Fatalf("basename: %q %v", got, err)
	}
	if _, err := parseSHA256Sums(sums, "missing.exe"); err == nil {
		t.Fatal("missing entry must fail")
	}
}

func TestVerifySHA256(t *testing.T) {
	payload := []byte("torbit-bridge-test")
	sum := sha256.Sum256(payload)
	expected := hex.EncodeToString(sum[:])
	if err := verifySHA256(payload, strings.ToUpper(expected)); err != nil {
		t.Fatal(err)
	}
	if err := verifySHA256([]byte("tampered"), expected); err == nil {
		t.Fatal("tampered payload must fail")
	}
}

func TestReplaceExeAtReplacesCleanly(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "torbit-bridge.exe")
	if err := os.WriteFile(target, []byte("old-binary"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := replaceExeAt(target, []byte("new-binary")); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(target)
	if string(got) != "new-binary" {
		t.Fatalf("content: %q", got)
	}
	if _, err := os.Stat(target + ".new"); !os.IsNotExist(err) {
		t.Fatal(".new must be gone")
	}
	if _, err := os.Stat(target + ".old"); !os.IsNotExist(err) {
		t.Fatal(".old must be gone")
	}
}
