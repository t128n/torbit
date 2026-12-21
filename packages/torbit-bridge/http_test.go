package main

import (
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func testSigner(t *testing.T) (*fileKeyStore, *p256Signer, string) {
	t.Helper()
	ks, err := openFileKeyStore()
	if err != nil {
		t.Fatal(err)
	}
	created, err := ks.create("Torbit-Bridge-http-test")
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ks.open("Torbit-Bridge-http-test")
	if err != nil {
		t.Fatal(err)
	}
	return ks, signer, created.spkiBase64
}

func TestSendMessageSignsAndPostsMIME(t *testing.T) {
	tempDir(t)
	_, signer, spki := testSigner(t)
	var verified bool
	var gotType string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		gotType = r.Header.Get("Content-Type")
		ts := r.Header.Get(HeaderTimestamp)
		nonce := r.Header.Get(HeaderNonce)
		sig, _ := base64.StdEncoding.DecodeString(r.Header.Get(HeaderSignature))
		msg := signedString(ts, nonce, "dev-1", body)
		verified = verifyP1363(spki, []byte(msg), sig)
		w.WriteHeader(200)
	}))
	defer server.Close()

	h, _ := newHTTPClient()
	cfg := &Config{Server: server.URL, DeviceID: "dev-1"}
	r := sendMessage(h, cfg, signer, []byte("Subject: hi\r\n\r\nbody\r\n"))
	if r.outcome != outcomeDelivered || r.status != 200 {
		t.Fatalf("result: %+v", r)
	}
	if !verified {
		t.Fatal("server could not verify signature")
	}
	if gotType != "message/rfc822" {
		t.Fatalf("content type: %s", gotType)
	}
}

func TestSendMessageStatusMapping(t *testing.T) {
	tempDir(t)
	_, signer, _ := testSigner(t)
	cases := []struct {
		status int
		body   string
		want   Outcome
	}{
		{200, "", outcomeDelivered},
		{500, "", outcomeRetry},
		{429, "", outcomeRetry},
		{408, "", outcomeRetry},
		{401, `{"error":"device_revoked"}`, outcomePermanent},
		{401, "nope", outcomeAbort},
		{404, "", outcomePermanent},
		{413, "", outcomePermanent},
		{400, "", outcomePermanent},
	}
	for _, c := range cases {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(c.status)
			_, _ = w.Write([]byte(c.body))
		}))
		h, _ := newHTTPClient()
		r := sendMessage(h, &Config{Server: server.URL, DeviceID: "dev"}, signer, []byte("mime"))
		server.Close()
		if r.outcome != c.want {
			t.Fatalf("status %d: %v want %v", c.status, r.outcome, c.want)
		}
	}
}

func TestSendMessageRejectsOversizedBody(t *testing.T) {
	tempDir(t)
	_, signer, _ := testSigner(t)
	h, _ := newHTTPClient()
	r := sendMessage(h, &Config{Server: "https://orbit.example.com", DeviceID: "dev"}, signer, make([]byte, MaxBodyBytes+1))
	if r.outcome != outcomePermanent || r.status != 413 {
		t.Fatalf("oversized: %+v", r)
	}
}

func TestSendMessageNetworkFailureRetries(t *testing.T) {
	tempDir(t)
	_, signer, _ := testSigner(t)
	h, _ := newHTTPClient()
	r := sendMessage(h, &Config{Server: "http://127.0.0.1:1", DeviceID: "dev"}, signer, []byte("mime"))
	if r.outcome != outcomeRetry || r.status != 0 {
		t.Fatalf("network failure: %+v", r)
	}
}

func TestAssertServerURL(t *testing.T) {
	valid := []string{"https://orbit.example.com", "http://localhost:3000", "http://127.0.0.1:8080", "http://[::1]:8080"}
	for _, s := range valid {
		if err := assertServerURL(s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	invalid := []string{"http://orbit.example.com", "ftp://orbit.example.com", "orbit.example.com", ""}
	for _, s := range invalid {
		if err := assertServerURL(s); err == nil {
			t.Fatalf("%s must fail", s)
		}
	}
}

func TestRequestSurfacesABodyReadError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100")
		w.WriteHeader(200)
		_, _ = w.Write([]byte("short")) // less than Content-Length, so the body read fails.
	}))
	defer server.Close()

	h, _ := newHTTPClient()
	rep := h.request(http.MethodGet, server.URL, map[string]string{}, "", nil)
	if rep.err == nil {
		t.Fatal("a truncated body must surface a read error, not be silently ignored")
	}
}

func TestParseHTTPDate(t *testing.T) {
	if parseHTTPDate("Fri, 04 Dec 2026 12:00:00 GMT") == nil {
		t.Fatal("HTTP date must parse")
	}
	if parseHTTPDate("not a date") != nil {
		t.Fatal("garbage must not parse")
	}
}

func TestSendItemLogsAndMapsReadErrors(t *testing.T) {
	tempDir(t)
	_, signer, _ := testSigner(t)
	h, _ := newHTTPClient()
	cfg := &Config{Server: "https://orbit.example.com", DeviceID: "dev"}
	adapter := &mcpOutlookAdapter{client: nil}
	r, err := sendItem(h, cfg, signer, itemRef{entryID: "x", size: MaxBodyBytes + 1}, adapter)
	if err != nil || r.outcome != outcomePermanent || r.status != 413 {
		t.Fatalf("oversized item: %+v %v", r, err)
	}
	logs := readRecentLogs(5)
	if len(logs) == 0 || !strings.Contains(logs[len(logs)-1], "x -> Permanent") {
		t.Fatalf("logs: %v", logs)
	}
}
