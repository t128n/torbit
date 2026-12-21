package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCredentialHeaders(t *testing.T) {
	api := credential{kind: credentialAPI, value: "orb_secret"}
	h := api.headers("https://orbit.example.com:8443/path")
	if h["Origin"] != "https://orbit.example.com:8443" || h["Accept"] != "application/json" {
		t.Fatalf("api headers: %+v", h)
	}
	if h["Authorization"] != "Bearer orb_secret" {
		t.Fatalf("authorization: %+v", h)
	}
	if _, ok := h["Cookie"]; ok {
		t.Fatal("api credential must not send a cookie")
	}

	sess := credential{kind: credentialSession, value: "sess-123"}
	h2 := sess.headers("http://localhost:3000")
	if h2["Origin"] != "http://localhost:3000" {
		t.Fatalf("origin: %+v", h2)
	}
	if h2["Cookie"] != "__Host-orbit_session=sess-123" {
		t.Fatalf("cookie: %+v", h2)
	}
	if _, ok := h2["Authorization"]; ok {
		t.Fatal("session credential must not send a bearer token")
	}
}

func TestEnrollSendsExpectedRequestAndWritesConfig(t *testing.T) {
	tempDir(t)
	var gotPath, gotBody, gotAuth string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		var payload map[string]string
		_ = json.NewDecoder(r.Body).Decode(&payload)
		gotBody = payload["name"] + "|" + payload["public_key"]
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"dev-1","address":"inbox@orbit.example.com","name":"Work PC"}`))
	}))
	defer server.Close()

	h, _ := newHTTPClient()
	// httptest's TLS certificate is not trusted by the default pool; use its client.
	h.client = server.Client()
	ks, err := openFileKeyStore()
	if err != nil {
		t.Fatal(err)
	}
	creds := credential{kind: credentialSession, value: "sess"}
	cfg, err := enroll(h, ks, server.URL, "ws-42", stringPtr("Work PC"), creds, false)
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/api/v1/workspaces/ws-42/mail/bridge/devices" {
		t.Fatalf("path: %s", gotPath)
	}
	if gotAuth != "" {
		t.Fatalf("session enroll must not use bearer: %q", gotAuth)
	}
	if !strings.HasPrefix(gotBody, "Work PC|") {
		t.Fatalf("body: %s", gotBody)
	}
	if cfg.DeviceID != "dev-1" || cfg.Address != "inbox@orbit.example.com" || cfg.DeviceName != "Work PC" {
		t.Fatalf("config: %+v", cfg)
	}
	stored, err := readConfig()
	if err != nil || stored == nil || stored.DeviceID != "dev-1" {
		t.Fatalf("stored config: %+v %v", stored, err)
	}
	if _, err := ks.open(cfg.KeyName); err != nil {
		t.Fatalf("key not created: %v", err)
	}

	if _, err := enroll(h, ks, server.URL, "ws-42", nil, creds, false); err == nil ||
		!strings.Contains(err.Error(), "already enrolled") {
		t.Fatalf("second enroll without force: %v", err)
	}
}

func TestEnrollEscapesWorkspaceIDInPath(t *testing.T) {
	tempDir(t)
	var gotPath string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.EscapedPath()
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"dev-1","address":"inbox@orbit.example.com","name":"Work PC"}`))
	}))
	defer server.Close()

	h, _ := newHTTPClient()
	h.client = server.Client()
	ks, err := openFileKeyStore()
	if err != nil {
		t.Fatal(err)
	}
	creds := credential{kind: credentialSession, value: "sess"}
	if _, err := enroll(h, ks, server.URL, "ws/42 x", stringPtr("Work PC"), creds, false); err != nil {
		t.Fatal(err)
	}
	if gotPath != "/api/v1/workspaces/ws%2F42%20x/mail/bridge/devices" {
		t.Fatalf("workspace id must be path-escaped: %s", gotPath)
	}
}

func TestEnrollFailuresMapStatus(t *testing.T) {
	cases := map[int]string{
		401: "did not accept the credential",
		404: "Check the workspace id",
		500: "enrollment failed with status 500",
	}
	for status, want := range cases {
		t.Run(http.StatusText(status), func(t *testing.T) {
			tempDir(t)
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(status)
			}))
			defer server.Close()
			h, _ := newHTTPClient()
			h.client = server.Client()
			ks, _ := openFileKeyStore()
			_, err := enroll(h, ks, server.URL, "ws", nil, credential{kind: credentialAPI, value: "t"}, false)
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("status %d: %v", status, err)
			}
			if _, statErr := readConfig(); statErr != nil {
				t.Fatalf("config: %v", statErr)
			}
			if cfg, _ := readConfig(); cfg != nil {
				t.Fatal("failed enroll must not write config")
			}
		})
	}
}

func TestRevokeLocalOnlyRemovesKeyConfigAndState(t *testing.T) {
	tempDir(t)
	h, _ := newHTTPClient()
	ks, _ := openFileKeyStore()
	created, err := ks.create("Torbit-Bridge-test")
	if err != nil {
		t.Fatal(err)
	}
	_ = writeConfig(&Config{Server: "https://orbit.example.com", WorkspaceID: "ws", DeviceID: "dev-1", KeyName: "Torbit-Bridge-test", KeyProvider: created.provider})
	if err := writeStateTo(mustDataDir(t), &State{Version: 1, Items: map[string]ItemRecord{}, Pending: []string{}}); err != nil {
		t.Fatal(err)
	}

	if err := revoke(h, ks, nil, true); err != nil {
		t.Fatal(err)
	}
	if cfg, _ := readConfig(); cfg != nil {
		t.Fatal("config must be gone")
	}
	if _, err := ks.open("Torbit-Bridge-test"); err == nil {
		t.Fatal("key must be gone")
	}
}

func mustDataDir(t *testing.T) string {
	t.Helper()
	dir, err := dataDir()
	if err != nil {
		t.Fatal(err)
	}
	return dir
}
