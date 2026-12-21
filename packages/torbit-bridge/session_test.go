package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// setupFakeMCP points the bridge at this test binary acting as a minimal
// msoutlook-mcp server. Each spawned process appends a line to the returned
// counter file so tests can assert process reuse and reconnects.
func setupFakeMCP(t *testing.T) string {
	t.Helper()
	counter := filepath.Join(t.TempDir(), "spawns")
	t.Setenv("TORBIT_TEST_MCP_HELPER", "1")
	t.Setenv("TORBIT_TEST_MCP_COUNTER", counter)
	t.Setenv("MSOUTLOOK_MCP_BIN", os.Args[0])
	t.Setenv("MSOUTLOOK_MCP_ARGS", "-test.run=^TestHelperMCPProcess$")
	return counter
}

func spawnCount(path string) int {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	return strings.Count(string(data), "\n")
}

func waitDead(client *mcpClient) bool {
	deadline := time.Now().Add(2 * time.Second)
	for client.alive() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	return !client.alive()
}

func TestMCPSessionReusesProcessAndReconnects(t *testing.T) {
	counter := setupFakeMCP(t)
	t.Setenv("TORBIT_BRIDGE_HOME", t.TempDir())
	s := newMCPSession(10 * time.Second)
	defer s.shutdown()

	h := s.health()
	if !h.available || h.authStatus != authAuthenticated || h.version != "0.3.1" {
		t.Fatalf("health: %+v", h)
	}
	if got := spawnCount(counter); got != 1 {
		t.Fatalf("health spawns: %d", got)
	}

	if h = s.health(); !h.available {
		t.Fatalf("second health: %+v", h)
	}
	if got := spawnCount(counter); got != 1 {
		t.Fatalf("health must reuse the process: %d spawns", got)
	}

	adapter, err := s.adapter()
	if err != nil {
		t.Fatal(err)
	}
	if _, lerr := adapter.list(time.Now().Add(-time.Hour)); lerr != nil {
		t.Fatal(lerr)
	}
	if got := spawnCount(counter); got != 1 {
		t.Fatalf("sweep must reuse the health process: %d spawns", got)
	}

	if err := adapter.client.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if !waitDead(adapter.client) {
		t.Fatal("client did not notice the dead process")
	}
	h = s.health()
	if !h.available {
		t.Fatalf("health after death: %+v", h)
	}
	if got := spawnCount(counter); got != 2 {
		t.Fatalf("dead process must reconnect once: %d spawns", got)
	}

	s.reset()
	if h = s.health(); !h.available {
		t.Fatalf("health after reset: %+v", h)
	}
	if got := spawnCount(counter); got != 3 {
		t.Fatalf("reset must close the process: %d spawns", got)
	}

	s.shutdown()
	if h = s.health(); h.available {
		t.Fatal("shutdown session must not reconnect")
	}
	if got := spawnCount(counter); got != 3 {
		t.Fatalf("shutdown must not spawn: %d spawns", got)
	}
}

func TestEngineReconnectsDeadMCPClientBetweenAttempts(t *testing.T) {
	counter := setupFakeMCP(t)
	dir := t.TempDir()
	t.Setenv("TORBIT_BRIDGE_HOME", dir)
	_, signer, _ := testSigner(t)
	h, _ := newHTTPClient()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		w.WriteHeader(200)
	}))
	defer server.Close()

	sess := newMCPSession(5 * time.Second)
	defer sess.shutdown()
	adapter, mcpErr := sess.adapter()
	if mcpErr != nil {
		t.Fatal(mcpErr)
	}
	// A round trip forces the fake process past its startup and counter
	// write before it is killed below.
	if _, lerr := adapter.list(time.Now().Add(-time.Hour)); lerr != nil {
		t.Fatal(lerr)
	}
	if got := spawnCount(counter); got != 1 {
		t.Fatalf("expected exactly one initial spawn: %d", got)
	}
	if err := adapter.client.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if !waitDead(adapter.client) {
		t.Fatal("client did not notice the dead process")
	}

	eng := newEngine(h, &Config{Server: server.URL, DeviceID: "dev-1"}, signer, adapter)
	eng.adapterProvider = func() (outlookAdapter, *mcpError) { return sess.adapter() }
	eng.retryDelays = []int{0}

	st := newState()
	out := eng.deliverItems(&st, []itemRef{{entryID: "msg-1", receivedTime: time.Now()}}, &sweepLog{})
	if out.fatalErr != nil {
		t.Fatalf("unexpected fatal error: %v", out.fatalErr)
	}
	if out.delivered != 1 || len(out.unresolved) != 0 {
		t.Fatalf("expected the dead client to be reconnected and the item delivered: %+v", out)
	}
	if got := spawnCount(counter); got != 2 {
		t.Fatalf("expected exactly one reconnect spawn: %d", got)
	}
}

func TestDiagnoseWithHealthUsesProvidedHealthWithoutSpawning(t *testing.T) {
	counter := setupFakeMCP(t)
	t.Setenv("TORBIT_BRIDGE_HOME", t.TempDir())
	h, err := newHTTPClient()
	if err != nil {
		t.Fatal(err)
	}

	okChecks := diagnoseWithHealth(h, mcpHealth{available: true, version: "0.3.1", authStatus: authAuthenticated})
	if got := spawnCount(counter); got != 0 {
		t.Fatalf("diagnoseWithHealth spawned msoutlook-mcp %d times", got)
	}
	foundMCP, foundAuth := false, false
	for _, c := range okChecks {
		switch c.name {
		case mcpName:
			foundMCP = true
			if c.level != checkOK || !strings.Contains(c.detail, "0.3.1") {
				t.Fatalf("mcp check: %+v", c)
			}
		case "Outlook auth":
			foundAuth = true
			if c.level != checkOK {
				t.Fatalf("auth check: %+v", c)
			}
		}
	}
	if !foundMCP || !foundAuth {
		t.Fatalf("missing checks: %+v", okChecks)
	}

	failChecks := diagnoseWithHealth(h, mcpHealth{available: false, err: "boom"})
	if got := spawnCount(counter); got != 0 {
		t.Fatalf("diagnoseWithHealth spawned on failure path %d times", got)
	}
	foundFail := false
	for _, c := range failChecks {
		if c.name == mcpName {
			foundFail = true
			if c.level != checkFail || c.detail != "boom" {
				t.Fatalf("mcp fail check: %+v", c)
			}
		}
		if c.name == "Outlook auth" {
			t.Fatalf("Outlook auth must be omitted when mcp is unavailable: %+v", c)
		}
	}
	if !foundFail {
		t.Fatalf("missing mcp fail check: %+v", failChecks)
	}
}

func TestUISnapshotProbesHealthOnceAndReusesProcess(t *testing.T) {
	counter := setupFakeMCP(t)
	t.Setenv("TORBIT_BRIDGE_HOME", t.TempDir())
	st := newUIState()
	st.test = true
	defer st.stop()
	h, err := newHTTPClient()
	if err != nil {
		t.Fatal(err)
	}

	snap := st.snapshotWith(h, noticeView{})
	if !snap.mcpAvailable || snap.mcpVersion != "0.3.1" || snap.outlookAuth != authAuthenticated {
		t.Fatalf("snapshot: %+v", snap)
	}
	if got := spawnCount(counter); got != 1 {
		t.Fatalf("snapshot must probe health once: %d spawns", got)
	}

	_ = st.snapshotWith(h, noticeView{})
	if got := spawnCount(counter); got != 1 {
		t.Fatalf("second snapshot must reuse the process: %d spawns", got)
	}
}

func TestSyncNowReusesAndReconnectsMCPSession(t *testing.T) {
	counter := setupFakeMCP(t)
	dir := t.TempDir()
	t.Setenv("TORBIT_BRIDGE_HOME", dir)

	keys, err := openFileKeyStore()
	if err != nil {
		t.Fatal(err)
	}
	created, err := keys.create("Torbit-Bridge-test")
	if err != nil {
		t.Fatal(err)
	}
	cfg := &Config{
		Server:      "http://127.0.0.1:1",
		WorkspaceID: "ws-1",
		DeviceID:    "dev-1",
		Address:     "inbox@orbit.example.com",
		DeviceName:  "Laptop",
		KeyName:     "Torbit-Bridge-test",
		KeyProvider: created.provider,
		EnrolledAt:  "2026-12-04T14:00:00Z",
	}
	if err := writeConfigTo(dir, cfg); err != nil {
		t.Fatal(err)
	}
	h, err := newHTTPClient()
	if err != nil {
		t.Fatal(err)
	}
	st := newUIState()
	st.test = true
	defer st.stop()

	msg, ok := st.syncNow(h)
	if !ok || msg != "Delivered 0, pending 0" {
		t.Fatalf("syncNow: %q %v", msg, ok)
	}
	if got := spawnCount(counter); got != 1 {
		t.Fatalf("first sync spawns: %d", got)
	}

	if msg, ok = st.syncNow(h); !ok || msg != "Delivered 0, pending 0" {
		t.Fatalf("second syncNow: %q %v", msg, ok)
	}
	if got := spawnCount(counter); got != 1 {
		t.Fatalf("sync must keep the process: %d spawns", got)
	}

	st.mcp.mu.Lock()
	client := st.mcp.client
	st.mcp.mu.Unlock()
	if client == nil {
		t.Fatal("session client missing")
	}
	if err := client.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if !waitDead(client) {
		t.Fatal("client did not notice the dead process")
	}
	if msg, ok = st.syncNow(h); !ok || msg != "Delivered 0, pending 0" {
		t.Fatalf("syncNow after death: %q %v", msg, ok)
	}
	if got := spawnCount(counter); got != 2 {
		t.Fatalf("sync after death must reconnect once: %d spawns", got)
	}
}
