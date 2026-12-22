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

func writeTestKeypair(t *testing.T) (privPEM, pubPEM []byte) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	privDER, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	pubDER, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	privPEM = pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privDER})
	pubPEM = pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER})
	return privPEM, pubPEM
}

func TestSignThenVerifyRoundTrip(t *testing.T) {
	privPEM, pubPEM := writeTestKeypair(t)
	dir := t.TempDir()
	in := filepath.Join(dir, "SHA256SUMS")
	pubPath := filepath.Join(dir, "pub.pem")
	sigPath := filepath.Join(dir, "SHA256SUMS.sig")
	if err := os.WriteFile(in, []byte("fake-hash  fake-asset\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pubPath, pubPEM, 0o644); err != nil {
		t.Fatal(err)
	}

	t.Setenv("TORBIT_RELEASE_SIGNING_KEY", string(privPEM))
	if err := runSign([]string{"-in", in, "-out", sigPath}); err != nil {
		t.Fatalf("sign: %v", err)
	}
	if err := runVerify([]string{"-pub", pubPath, "-in", in, "-sig", sigPath}); err != nil {
		t.Fatalf("verify: %v", err)
	}
}

func TestVerifyRejectsTamperedFile(t *testing.T) {
	privPEM, pubPEM := writeTestKeypair(t)
	dir := t.TempDir()
	in := filepath.Join(dir, "SHA256SUMS")
	pubPath := filepath.Join(dir, "pub.pem")
	sigPath := filepath.Join(dir, "SHA256SUMS.sig")
	os.WriteFile(in, []byte("original content\n"), 0o644)
	os.WriteFile(pubPath, pubPEM, 0o644)

	t.Setenv("TORBIT_RELEASE_SIGNING_KEY", string(privPEM))
	if err := runSign([]string{"-in", in, "-out", sigPath}); err != nil {
		t.Fatalf("sign: %v", err)
	}
	if err := os.WriteFile(in, []byte("tampered content\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runVerify([]string{"-pub", pubPath, "-in", in, "-sig", sigPath}); err == nil {
		t.Fatal("expected verify to reject a tampered file")
	}
}

func TestVerifyRejectsWrongKey(t *testing.T) {
	privPEM, _ := writeTestKeypair(t)
	_, otherPubPEM := writeTestKeypair(t)
	dir := t.TempDir()
	in := filepath.Join(dir, "SHA256SUMS")
	pubPath := filepath.Join(dir, "pub.pem")
	sigPath := filepath.Join(dir, "SHA256SUMS.sig")
	os.WriteFile(in, []byte("content\n"), 0o644)
	os.WriteFile(pubPath, otherPubPEM, 0o644)

	t.Setenv("TORBIT_RELEASE_SIGNING_KEY", string(privPEM))
	if err := runSign([]string{"-in", in, "-out", sigPath}); err != nil {
		t.Fatalf("sign: %v", err)
	}
	if err := runVerify([]string{"-pub", pubPath, "-in", in, "-sig", sigPath}); err == nil {
		t.Fatal("expected verify to reject a signature from a different key")
	}
}

func TestSignFailsWithoutKey(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "SHA256SUMS")
	os.WriteFile(in, []byte("content\n"), 0o644)

	t.Setenv("TORBIT_RELEASE_SIGNING_KEY", "")
	err := runSign([]string{"-in", in, "-out", filepath.Join(dir, "SHA256SUMS.sig")})
	if err == nil || !strings.Contains(err.Error(), "TORBIT_RELEASE_SIGNING_KEY") {
		t.Fatalf("expected a clear error naming the missing env var, got %v", err)
	}
}
