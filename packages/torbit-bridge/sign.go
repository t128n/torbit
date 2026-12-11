package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

const (
	SignatureFormat = "torbit-bridge-v1"
	HeaderTimestamp = "X-Torbit-Timestamp"
	HeaderNonce     = "X-Torbit-Nonce"
	HeaderSignature = "X-Torbit-Signature"
	MaxBodyBytes    = 2_097_152
)

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// newNonce is the UUIDv4 bytes in unpadded base64url, the nonce the Rust bridge
// sent.
func newNonce() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return base64.RawURLEncoding.EncodeToString(b[:])
}

func signedString(timestamp, nonce, deviceID string, body []byte) string {
	return fmt.Sprintf("%s\n%s\n%s\n%s\n%s", SignatureFormat, timestamp, nonce, deviceID, sha256Hex(body))
}

// p256Signer signs with a file-backed P-256 key.
type p256Signer struct {
	key *ecdsa.PrivateKey
}

func p256SignerFromPKCS8(der []byte) (*p256Signer, error) {
	parsed, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		return nil, fmt.Errorf("invalid P-256 PKCS#8 key: %w", err)
	}
	key, ok := parsed.(*ecdsa.PrivateKey)
	if !ok || key.Curve != elliptic.P256() {
		return nil, fmt.Errorf("invalid P-256 PKCS#8 key: not a P-256 key")
	}
	return &p256Signer{key: key}, nil
}

// sign returns the raw 64-byte P1363 signature (r || s).
func (s *p256Signer) sign(message []byte) []byte {
	digest := sha256.Sum256(message)
	r, ss, err := ecdsa.Sign(rand.Reader, s.key, digest[:])
	if err != nil {
		panic(err)
	}
	out := make([]byte, 64)
	r.FillBytes(out[:32])
	ss.FillBytes(out[32:])
	return out
}

func (s *p256Signer) spkiBase64() (string, error) {
	der, err := x509.MarshalPKIXPublicKey(&s.key.PublicKey)
	if err != nil {
		return "", fmt.Errorf("encode public key: %w", err)
	}
	return base64.StdEncoding.EncodeToString(der), nil
}

func verifyP1363(spkiBase64 string, message, sigBytes []byte) bool {
	der, err := base64.StdEncoding.DecodeString(spkiBase64)
	if err != nil {
		return false
	}
	parsed, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return false
	}
	pub, ok := parsed.(*ecdsa.PublicKey)
	if !ok || len(sigBytes) != 64 {
		return false
	}
	r := new(big.Int).SetBytes(sigBytes[:32])
	ss := new(big.Int).SetBytes(sigBytes[32:])
	digest := sha256.Sum256(message)
	return ecdsa.Verify(pub, digest[:], r, ss)
}

func requestHeaders(deviceID string, body []byte, signer *p256Signer, timestamp, nonce string) map[string]string {
	ts := timestamp
	if ts == "" {
		ts = fmt.Sprintf("%d", time.Now().Unix())
	}
	nc := nonce
	if nc == "" {
		nc = newNonce()
	}
	sig := signer.sign([]byte(signedString(ts, nc, deviceID, body)))
	return map[string]string{
		HeaderTimestamp: ts,
		HeaderNonce:     nc,
		HeaderSignature: base64.StdEncoding.EncodeToString(sig),
	}
}

type createdKey struct {
	provider   string
	spkiBase64 string
}

// fileKeyStore is the P-256 key store under <data dir>/keys/.
type fileKeyStore struct {
	dir string
}

func openFileKeyStore() (*fileKeyStore, error) {
	dir, err := dataDir()
	if err != nil {
		return nil, err
	}
	keyDir := filepath.Join(dir, "keys")
	if err := os.MkdirAll(keyDir, 0o700); err != nil {
		return nil, fmt.Errorf("create %s: %w", keyDir, err)
	}
	return &fileKeyStore{dir: keyDir}, nil
}

func (ks *fileKeyStore) keyPath(name string) string {
	return filepath.Join(ks.dir, name+".pkcs8.pem")
}

func (ks *fileKeyStore) create(name string) (createdKey, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return createdKey{}, fmt.Errorf("generate key: %w", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return createdKey{}, fmt.Errorf("encode key: %w", err)
	}
	block := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	path := ks.keyPath(name)
	if err := os.WriteFile(path, block, 0o600); err != nil {
		return createdKey{}, fmt.Errorf("write %s: %w", path, err)
	}
	if runtime.GOOS != "windows" {
		_ = os.Chmod(path, 0o600)
	}
	spki, err := (&p256Signer{key: key}).spkiBase64()
	if err != nil {
		return createdKey{}, err
	}
	return createdKey{provider: "file-p256", spkiBase64: spki}, nil
}

func (ks *fileKeyStore) open(name string) (*p256Signer, error) {
	path := ks.keyPath(name)
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	block, _ := pem.Decode(raw)
	if block == nil || block.Type != "PRIVATE KEY" {
		return nil, fmt.Errorf("parse %s: invalid PKCS#8 PEM", path)
	}
	signer, err := p256SignerFromPKCS8(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	return signer, nil
}

func (ks *fileKeyStore) publicKey(name string) (string, error) {
	signer, err := ks.open(name)
	if err != nil {
		return "", err
	}
	return signer.spkiBase64()
}

func (ks *fileKeyStore) delete(name string) error {
	path := ks.keyPath(name)
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove %s: %w", path, err)
	}
	return nil
}
