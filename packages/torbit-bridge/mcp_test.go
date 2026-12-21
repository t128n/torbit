package main

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestMeetsFloorUsesSemverComparison(t *testing.T) {
	if !meetsFloor("0.3.0") || !meetsFloor("0.4.0") || !meetsFloor("v0.3.1") {
		t.Fatal("floor check")
	}
	if meetsFloor("0.2.9") || meetsFloor("") {
		t.Fatal("below floor must fail")
	}
}

func TestParseRPCLineMatchesIDAndExtractsResultOrError(t *testing.T) {
	if _, ok := parseRPCLine("not json", 1); ok {
		t.Fatal("garbage must not parse")
	}
	if _, ok := parseRPCLine(`{"jsonrpc":"2.0","id":2,"result":{}}`, 1); ok {
		t.Fatal("wrong id must not parse")
	}
	parsed, ok := parseRPCLine(`{"jsonrpc":"2.0","id":1,"result":{"ok":true}}`, 1)
	if !ok || parsed.err != nil {
		t.Fatalf("result: %+v", parsed)
	}
	obj, _ := parsed.value.(map[string]any)
	if obj["ok"] != true {
		t.Fatalf("value: %+v", parsed.value)
	}
	parsed, ok = parseRPCLine(`{"jsonrpc":"2.0","id":1,"error":{"code":-32601,"message":"Method not found"}}`, 1)
	if !ok || parsed.err == nil || parsed.err.retryable {
		t.Fatalf("error: %+v", parsed)
	}
	if parsed.err.message != "msoutlook-mcp error: Method not found" {
		t.Fatalf("message: %s", parsed.err.message)
	}
}

func TestExtractPayloadPrefersStructuredContent(t *testing.T) {
	var structured map[string]any
	_ = json.Unmarshal([]byte(`{"structuredContent":{"status":"AUTHENTICATED"},"content":[{"type":"text","text":"{\"status\":\"ignored\"}"}]}`), &structured)
	payload, ok := extractPayload(structured)
	if !ok {
		t.Fatal("structured payload missing")
	}
	if payload.(map[string]any)["status"] != "AUTHENTICATED" {
		t.Fatalf("payload: %+v", payload)
	}

	var textOnly map[string]any
	_ = json.Unmarshal([]byte(`{"content":[{"type":"text","text":"{\"version\":\"0.3.1\"}"}]}`), &textOnly)
	payload, ok = extractPayload(textOnly)
	if !ok || payload.(map[string]any)["version"] != "0.3.1" {
		t.Fatalf("text payload: %+v", payload)
	}

	if _, ok := extractPayload(map[string]any{}); ok {
		t.Fatal("empty result must not have a payload")
	}
}

func TestClassifyToolError(t *testing.T) {
	auth := classifyToolError(map[string]any{"error": "AUTH_REQUIRED", "message": "Login needed."})
	if auth.retryable || auth.message != "Login needed. Run \"msoutlook login\" to sign in to Outlook." {
		t.Fatalf("auth: %+v", auth)
	}
	if auth.toolError {
		t.Fatal("an auth error must stay transport/fatal, not per-item")
	}
	rate := classifyToolError(map[string]any{"error": "RATE_LIMITED", "message": "Slow down"})
	if !rate.retryable {
		t.Fatal("rate limit must retry")
	}
	if !rate.toolError {
		t.Fatal("a tool error must be marked per-item")
	}
	generic := classifyToolError(map[string]any{"error": "BAD_REQUEST", "message": "Invalid"})
	if generic.retryable {
		t.Fatal("bad request must not retry")
	}
	if !generic.toolError {
		t.Fatal("a generic tool error must be marked per-item")
	}
}

func TestParseListPageFiltersBySinceAndPaginates(t *testing.T) {
	since := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	var val any
	_ = json.Unmarshal([]byte(`{
		"items": [
			{"entry_id": "old", "received_time": "2026-12-04T09:00:00Z", "size_bytes": 100},
			{"entry_id": "new", "received_at": "2026-12-04T11:00:00Z", "size_bytes": 250},
			{"entry_id": "", "received_time": "2026-12-04T12:00:00Z"}
		],
		"truncated": true,
		"next_cursor": "cur-2"
	}`), &val)
	items, truncated, next, err := parseListPage(val, since)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].entryID != "new" || items[0].size != 250 {
		t.Fatalf("items: %+v", items)
	}
	if !truncated || next != "cur-2" {
		t.Fatalf("pagination: %v %q", truncated, next)
	}
}

func TestParseListPageLogsAndSkipsUnparseableReceivedTime(t *testing.T) {
	tempDir(t)
	since := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	var val any
	_ = json.Unmarshal([]byte(`{
		"items": [
			{"entry_id": "ok", "received_time": "2026-12-04T11:00:00Z"},
			{"entry_id": "bad", "received_time": "not-a-time"}
		]
	}`), &val)
	items, _, _, err := parseListPage(val, since)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].entryID != "ok" {
		t.Fatalf("items: %+v", items)
	}
	logs := readRecentLogs(5)
	if len(logs) == 0 || !strings.Contains(logs[len(logs)-1], "bad") {
		t.Fatalf("expected a log entry naming the unparseable item: %v", logs)
	}
}

func TestAdapterReadClassifiesPerItemToolErrorsAsUnusableNotFatal(t *testing.T) {
	t.Setenv("TORBIT_TEST_MCP_HELPER", "1")
	client, spawnErr := spawnMCP(os.Args[0], []string{"-test.run=^TestHelperMCPProcess$"}, 10*time.Second)
	if spawnErr != nil {
		t.Fatal(spawnErr.message)
	}
	defer client.close()
	adapter := &mcpOutlookAdapter{client: client}

	if _, rerr := adapter.read("missing-item"); rerr == nil || rerr.kind != readUnusable {
		t.Fatalf("a per-item tool error must not be fatal: %+v", rerr)
	}
	if _, rerr := adapter.read("auth-expired-item"); rerr == nil || rerr.kind != readFatal {
		t.Fatalf("auth errors must stay fatal: %+v", rerr)
	}
	if _, rerr := adapter.read("msg-1"); rerr != nil {
		t.Fatalf("an ordinary item must still read fine: %+v", rerr)
	}
}

func TestParseDetailReturnsUnusableOnUndecodableAttachment(t *testing.T) {
	var val any
	_ = json.Unmarshal([]byte(`{"entry_id":"msg-3","attachments":[{"name":"bad.bin","data_base64":"not valid base64!!"}]}`), &val)
	_, rerr := parseDetail(val, "msg-3")
	if rerr == nil || rerr.kind != readUnusable {
		t.Fatalf("undecodable attachment must be unusable, not silently empty: %+v", rerr)
	}
}

func TestParseDetailMapsFieldsAttachmentsAndSkippedReason(t *testing.T) {
	var val any
	_ = json.Unmarshal([]byte(`{
		"entry_id": "msg-1",
		"received_time": "2026-12-04T12:00:00Z",
		"subject": "Hello",
		"sender_name": "Alice",
		"sender_smtp": "alice@example.com",
		"to": ["bob@example.com", "carol@example.com"],
		"body": "Plain text",
		"html": "<p>HTML</p>",
		"attachments": [{
			"filename": "note.txt",
			"mime_type": "text/plain",
			"is_inline": false,
			"data_base64": "`+base64.StdEncoding.EncodeToString([]byte("hello"))+`"
		}]
	}`), &val)
	it, rerr := parseDetail(val, "fallback")
	if rerr != nil {
		t.Fatal(rerr)
	}
	if it.entryID != "msg-1" || it.to != "bob@example.com, carol@example.com" || it.htmlBody != "<p>HTML</p>" {
		t.Fatalf("item: %+v", it)
	}
	if len(it.attachments) != 1 || it.attachments[0].fileName != "note.txt" || string(it.attachments[0].bytes) != "hello" {
		t.Fatalf("attachments: %+v", it.attachments)
	}

	var skipped any
	_ = json.Unmarshal([]byte(`{"entry_id":"msg-2","attachments":[{"name":"big.zip","skipped_reason":"too_large"}]}`), &skipped)
	_, rerr = parseDetail(skipped, "msg-2")
	if rerr == nil || rerr.kind != readUnusable || rerr.status != 413 {
		t.Fatalf("skipped: %+v", rerr)
	}
}

func TestRFC3339OffsetMatchesChrono(t *testing.T) {
	got := rfc3339Offset(time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC))
	if got != "2026-12-04T10:00:00+00:00" {
		t.Fatalf("offset: %s", got)
	}
}

func TestHelperMCPProcess(t *testing.T) {
	if os.Getenv("TORBIT_TEST_MCP_HELPER") != "1" {
		return
	}
	if counter := os.Getenv("TORBIT_TEST_MCP_COUNTER"); counter != "" {
		if f, err := os.OpenFile(counter, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
			_, _ = f.WriteString("1\n")
			_ = f.Close()
		}
	}
	reader := bufio.NewReader(os.Stdin)
	writer := bufio.NewWriter(os.Stdout)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		var req map[string]any
		if json.Unmarshal([]byte(line), &req) != nil {
			continue
		}
		method, _ := req["method"].(string)
		if method == "notifications/initialized" {
			continue
		}
		var result any = map[string]any{}
		if method == "tools/call" {
			params, _ := req["params"].(map[string]any)
			name, _ := params["name"].(string)
			args, _ := params["arguments"].(map[string]any)
			time.Sleep(2 * time.Millisecond)
			var payload any = map[string]any{"tool": name, "args": args}
			isErr := false
			switch name {
			case "health_check":
				payload = map[string]any{"version": "0.3.1", "session_present": true, "token_valid": true}
			case "outlook_status":
				payload = map[string]any{"status": "AUTHENTICATED", "has_session": true}
			case "list_mail":
				payload = map[string]any{"items": []any{}, "truncated": false, "next_cursor": ""}
			case "read_mail":
				switch entryID, _ := args["entry_id"].(string); entryID {
				case "missing-item":
					isErr = true
					payload = map[string]any{"error": "ITEM_NOT_FOUND", "message": "item missing"}
				case "auth-expired-item":
					isErr = true
					payload = map[string]any{"error": "AUTH_EXPIRED", "message": "sign in again"}
				default:
					payload = map[string]any{"entry_id": "msg-1", "received_time": "2026-12-04T12:00:00Z", "subject": "Hi", "body": "x"}
				}
			}
			result = map[string]any{"structuredContent": payload, "isError": isErr}
		}
		resp, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req["id"], "result": result})
		if _, err := writer.WriteString(string(resp) + "\n"); err != nil {
			return
		}
		if err := writer.Flush(); err != nil {
			return
		}
	}
}

func TestConcurrentCallSerializesMCPRPC(t *testing.T) {
	t.Setenv("TORBIT_TEST_MCP_HELPER", "1")
	client, spawnErr := spawnMCP(os.Args[0], []string{"-test.run=^TestHelperMCPProcess$"}, 10*time.Second)
	if spawnErr != nil {
		t.Fatal(spawnErr.message)
	}
	defer client.close()

	const n = 12
	var wg sync.WaitGroup
	errs := make(chan string, n)
	for i := 0; i < n; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			val, callErr := client.call("echo", map[string]any{"i": i})
			if callErr != nil {
				errs <- callErr.message
				return
			}
			obj, _ := val.(map[string]any)
			args, _ := obj["args"].(map[string]any)
			got, _ := args["i"].(float64)
			if obj["tool"] != "echo" || int(got) != i {
				errs <- fmt.Sprintf("mismatched response for %d: %+v", i, val)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for msg := range errs {
		t.Error(msg)
	}
}
