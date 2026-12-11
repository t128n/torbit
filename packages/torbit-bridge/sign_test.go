package main

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"testing"
)

type vectorFile struct {
	DeviceID              string       `json:"device_id"`
	PublicKeySPKIBase64   string       `json:"public_key_spki_base64"`
	PrivateKeyPKCS8Base64 string       `json:"private_key_pkcs8_base64"`
	Vectors               []vectorCase `json:"vectors"`
}

type vectorCase struct {
	Name                   string            `json:"name"`
	Path                   string            `json:"path"`
	Headers                map[string]string `json:"headers"`
	BodyBase64             string            `json:"body_base64"`
	SignedStringOfOriginal string            `json:"signed_string_of_original"`
	Expect                 struct {
		SignatureValid bool `json:"signature_valid"`
	} `json:"expect"`
}

func loadVectors(t *testing.T) vectorFile {
	t.Helper()
	raw, err := os.ReadFile("../../tests/bridge-vectors.json")
	if err != nil {
		t.Fatalf("read vectors: %v", err)
	}
	var vf vectorFile
	if err := json.Unmarshal(raw, &vf); err != nil {
		t.Fatalf("parse vectors: %v", err)
	}
	return vf
}

func lastPathSegment(p string) string {
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] == '/' {
			return p[i+1:]
		}
	}
	return p
}

func TestVerifiesAllBridgeSigningVectors(t *testing.T) {
	vf := loadVectors(t)
	for _, v := range vf.Vectors {
		body, err := base64.StdEncoding.DecodeString(v.BodyBase64)
		if err != nil {
			t.Fatalf("vector %s body: %v", v.Name, err)
		}
		ts := v.Headers[HeaderTimestamp]
		nonce := v.Headers[HeaderNonce]
		sig, _ := base64.StdEncoding.DecodeString(v.Headers[HeaderSignature])
		devID := lastPathSegment(v.Path)
		msg := signedString(ts, nonce, devID, body)
		if v.Expect.SignatureValid && msg != v.SignedStringOfOriginal {
			t.Fatalf("vector %s signed string mismatch\n got: %q\nwant: %q", v.Name, msg, v.SignedStringOfOriginal)
		}
		valid := verifyP1363(vf.PublicKeySPKIBase64, []byte(msg), sig)
		if valid != v.Expect.SignatureValid {
			t.Fatalf("vector %s: valid=%v want %v", v.Name, valid, v.Expect.SignatureValid)
		}
	}
}

func TestSignerMatchesVectorKey(t *testing.T) {
	vf := loadVectors(t)
	der, err := base64.StdEncoding.DecodeString(vf.PrivateKeyPKCS8Base64)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := p256SignerFromPKCS8(der)
	if err != nil {
		t.Fatal(err)
	}
	body := []byte("hello torbit go")
	headers := requestHeaders(vf.DeviceID, body, signer, "1790000000", "test-nonce")
	msg := signedString("1790000000", "test-nonce", vf.DeviceID, body)
	sig, _ := base64.StdEncoding.DecodeString(headers[HeaderSignature])
	if !verifyP1363(vf.PublicKeySPKIBase64, []byte(msg), sig) {
		t.Fatal("signature from vector key did not verify")
	}
}

func TestFileKeyStoreCreateOpenDelete(t *testing.T) {
	tempDir(t)
	ks, err := openFileKeyStore()
	if err != nil {
		t.Fatal(err)
	}
	created, err := ks.create("Torbit-Bridge-test")
	if err != nil {
		t.Fatal(err)
	}
	if created.provider != "file-p256" || created.spkiBase64 == "" {
		t.Fatalf("created: %+v", created)
	}
	signer, err := ks.open("Torbit-Bridge-test")
	if err != nil {
		t.Fatal(err)
	}
	msg := []byte("hello")
	if !verifyP1363(created.spkiBase64, msg, signer.sign(msg)) {
		t.Fatal("created key did not sign")
	}
	if pub, err := ks.publicKey("Torbit-Bridge-test"); err != nil || pub != created.spkiBase64 {
		t.Fatalf("public key: %q %v", pub, err)
	}
	if err := ks.delete("Torbit-Bridge-test"); err != nil {
		t.Fatal(err)
	}
	if _, err := ks.open("Torbit-Bridge-test"); err == nil {
		t.Fatal("key should be gone")
	}
}

func TestNewNonceIsUUIDv4Base64URL(t *testing.T) {
	nonce := newNonce()
	raw, err := base64.RawURLEncoding.DecodeString(nonce)
	if err != nil || len(raw) != 16 {
		t.Fatalf("nonce %q: %v", nonce, err)
	}
	if raw[6]>>4 != 4 {
		t.Fatalf("nonce is not UUIDv4: %x", raw)
	}
}
