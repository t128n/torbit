// Command sign signs a torbit release's SHA256SUMS with the Ed25519 private
// key in the TORBIT_RELEASE_SIGNING_KEY environment variable, or verifies an
// existing signature against a public key file. It exists because OpenSSL on
// windows-latest comes from Git for Windows and its version (and whether
// pkeyutl supports -rawin) isn't guaranteed, while Go's toolchain is already
// a required dependency of this repository. The signing key is read directly
// from the environment into memory; it is never written to disk, logged, or
// passed as a command-line argument.
package main

import (
	"crypto/ed25519"
	"crypto/x509"
	"encoding/pem"
	"flag"
	"fmt"
	"os"
)

func main() {
	if len(os.Args) < 2 {
		die("usage: sign <sign|verify> [flags]")
	}
	var err error
	switch os.Args[1] {
	case "sign":
		err = runSign(os.Args[2:])
	case "verify":
		err = runVerify(os.Args[2:])
	default:
		die(fmt.Sprintf("unknown subcommand %q; want sign or verify", os.Args[1]))
		return
	}
	if err != nil {
		die(err.Error())
	}
}

func die(msg string) {
	fmt.Fprintln(os.Stderr, msg)
	os.Exit(1)
}

func runSign(args []string) error {
	fs := flag.NewFlagSet("sign", flag.ExitOnError)
	in := fs.String("in", "", "file to sign (e.g. SHA256SUMS)")
	out := fs.String("out", "", "signature output path (e.g. SHA256SUMS.sig)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *in == "" || *out == "" {
		return fmt.Errorf("sign requires -in and -out")
	}
	keyPEM := os.Getenv("TORBIT_RELEASE_SIGNING_KEY")
	if keyPEM == "" {
		return fmt.Errorf("TORBIT_RELEASE_SIGNING_KEY is empty or unset; refusing to sign")
	}
	priv, err := parseEd25519PrivateKey([]byte(keyPEM))
	if err != nil {
		return fmt.Errorf("parse TORBIT_RELEASE_SIGNING_KEY: %w", err)
	}
	data, err := os.ReadFile(*in)
	if err != nil {
		return fmt.Errorf("read %s: %w", *in, err)
	}
	sig := ed25519.Sign(priv, data)
	if err := os.WriteFile(*out, sig, 0o600); err != nil {
		return fmt.Errorf("write %s: %w", *out, err)
	}
	fmt.Printf("signed %s -> %s (%d bytes)\n", *in, *out, len(sig))
	return nil
}

func runVerify(args []string) error {
	fs := flag.NewFlagSet("verify", flag.ExitOnError)
	pubPath := fs.String("pub", "", "public key PEM file")
	in := fs.String("in", "", "signed file")
	sigPath := fs.String("sig", "", "signature file")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *pubPath == "" || *in == "" || *sigPath == "" {
		return fmt.Errorf("verify requires -pub, -in, and -sig")
	}
	pubPEM, err := os.ReadFile(*pubPath)
	if err != nil {
		return fmt.Errorf("read %s: %w", *pubPath, err)
	}
	pub, err := parseEd25519PublicKey(pubPEM)
	if err != nil {
		return fmt.Errorf("parse %s: %w", *pubPath, err)
	}
	data, err := os.ReadFile(*in)
	if err != nil {
		return fmt.Errorf("read %s: %w", *in, err)
	}
	sig, err := os.ReadFile(*sigPath)
	if err != nil {
		return fmt.Errorf("read %s: %w", *sigPath, err)
	}
	if !ed25519.Verify(pub, data, sig) {
		return fmt.Errorf("%s does not verify %s against %s", *sigPath, *in, *pubPath)
	}
	fmt.Printf("ok: %s is signed by %s\n", *in, *pubPath)
	return nil
}

func parseEd25519PrivateKey(pemBytes []byte) (ed25519.PrivateKey, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, fmt.Errorf("no PEM block found")
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	priv, ok := key.(ed25519.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("key is %T, not an Ed25519 private key", key)
	}
	return priv, nil
}

func parseEd25519PublicKey(pemBytes []byte) (ed25519.PublicKey, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, fmt.Errorf("no PEM block found")
	}
	key, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	pub, ok := key.(ed25519.PublicKey)
	if !ok {
		return nil, fmt.Errorf("key is %T, not an Ed25519 public key", key)
	}
	return pub, nil
}
