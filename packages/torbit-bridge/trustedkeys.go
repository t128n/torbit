package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"fmt"
)

// trustedReleaseSigningKeys holds the raw Ed25519 public keys torbit-bridge
// trusts to sign a release's SHA256SUMS. A package-level var, not a const,
// so tests can swap in a throwaway keypair. The canonical copy of the
// current key is committed as torbit-release.pub.pem at the repository
// root (see docs/reference/release-signing.md); it's kept outside this
// module and hardcoded here instead of read with go:embed, because
// go:embed can't reach a file outside its module directory.
// TestTrustedReleaseSigningKeysMatchesCommittedPublicKey keeps the two in
// sync. Rotate by appending a new key here and in torbit-release.pub.pem,
// keeping the old key until every release it signed is out of support.
var trustedReleaseSigningKeys = []ed25519.PublicKey{
	decodeTrustedKey("/qpYaTA79eRClhMrmGLn//TPugoC3SsCXSA1QXddQms="),
}

func decodeTrustedKey(rawBase64 string) ed25519.PublicKey {
	raw, err := base64.StdEncoding.DecodeString(rawBase64)
	if err != nil || len(raw) != ed25519.PublicKeySize {
		panic("torbit-bridge: invalid trusted release signing key")
	}
	return ed25519.PublicKey(raw)
}

// verifyReleaseSignature checks sig (the raw contents of a release's
// SHA256SUMS.sig) against sums (the raw contents of its SHA256SUMS) using
// every key in trustedReleaseSigningKeys. runUpgrade must only trust the
// hashes in sums once this succeeds.
func verifyReleaseSignature(sums, sig []byte) error {
	if len(sig) != ed25519.SignatureSize {
		return fmt.Errorf("SHA256SUMS.sig is %d bytes, want %d", len(sig), ed25519.SignatureSize)
	}
	for _, key := range trustedReleaseSigningKeys {
		if ed25519.Verify(key, sums, sig) {
			return nil
		}
	}
	return fmt.Errorf("SHA256SUMS.sig does not verify against a trusted release signing key; refusing to trust SHA256SUMS")
}
