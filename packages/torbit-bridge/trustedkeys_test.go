package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func withTestTrustedKey(t *testing.T) (priv ed25519.PrivateKey, pub ed25519.PublicKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	old := trustedReleaseSigningKeys
	trustedReleaseSigningKeys = []ed25519.PublicKey{pub}
	t.Cleanup(func() { trustedReleaseSigningKeys = old })
	return priv, pub
}

func TestVerifyReleaseSignatureAcceptsValidSignature(t *testing.T) {
	priv, _ := withTestTrustedKey(t)
	sums := []byte("deadbeef  torbit-bridge-windows-x86_64-1.0.0.exe\n")
	sig := ed25519.Sign(priv, sums)
	if err := verifyReleaseSignature(sums, sig); err != nil {
		t.Fatalf("expected a valid signature to verify, got %v", err)
	}
}

func TestVerifyReleaseSignatureRejectsTamperedSums(t *testing.T) {
	priv, _ := withTestTrustedKey(t)
	sig := ed25519.Sign(priv, []byte("deadbeef  torbit-bridge-windows-x86_64-1.0.0.exe\n"))
	tampered := []byte("c0ffee00  torbit-bridge-windows-x86_64-1.0.0.exe\n")
	if err := verifyReleaseSignature(tampered, sig); err == nil {
		t.Fatal("expected a tampered SHA256SUMS to be rejected")
	}
}

func TestVerifyReleaseSignatureRejectsWrongKey(t *testing.T) {
	withTestTrustedKey(t)
	_, otherPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sums := []byte("deadbeef  torbit-bridge-windows-x86_64-1.0.0.exe\n")
	sig := ed25519.Sign(otherPriv, sums)
	if err := verifyReleaseSignature(sums, sig); err == nil {
		t.Fatal("expected a signature from an untrusted key to be rejected")
	}
}

func TestVerifyReleaseSignatureRejectsMissingSignature(t *testing.T) {
	withTestTrustedKey(t)
	if err := verifyReleaseSignature([]byte("deadbeef  asset.exe\n"), nil); err == nil {
		t.Fatal("expected a missing/empty signature to be rejected")
	}
}

func TestRequireSignedReleaseRejectsMissingSignature(t *testing.T) {
	release := releaseInfo{tagName: "torbit-v0.6.0+6"}
	err := requireSignedRelease(release)
	if err == nil || !strings.Contains(err.Error(), "0.6.0+7") {
		t.Fatalf("expected a clear unsigned-release error mentioning 0.6.0+7, got %v", err)
	}
}

func TestRequireSignedReleaseAcceptsSignedRelease(t *testing.T) {
	release := releaseInfo{tagName: "torbit-v0.6.0+7", sigURL: "https://example.com/SHA256SUMS.sig"}
	if err := requireSignedRelease(release); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestTrustedReleaseSigningKeysMatchesCommittedPublicKey(t *testing.T) {
	pemBytes, err := os.ReadFile(filepath.Join("..", "..", "torbit-release.pub.pem"))
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(pemBytes)
	if block == nil || block.Type != "PUBLIC KEY" {
		t.Fatal("torbit-release.pub.pem is not a PEM-encoded public key")
	}
	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		t.Fatalf("parse torbit-release.pub.pem: %v", err)
	}
	edPub, ok := parsed.(ed25519.PublicKey)
	if !ok {
		t.Fatalf("torbit-release.pub.pem is a %T, not an Ed25519 public key", parsed)
	}
	for _, key := range trustedReleaseSigningKeys {
		if key.Equal(edPub) {
			return
		}
	}
	t.Fatal("torbit-release.pub.pem does not match any key in trustedReleaseSigningKeys; keep them in sync (see docs/reference/release-signing.md)")
}
