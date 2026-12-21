package main

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	mcpName       = "msoutlook-mcp"
	mcpMinVersion = "0.3.0"
)

type mcpError struct {
	message   string
	retryable bool
	// toolError marks an error a tool call returned about the specific item
	// it was asked for (e.g. msoutlook-mcp could not find or open it), as
	// opposed to a transport, protocol, or auth failure that likely affects
	// every item. Only classifyToolError sets it, and never for auth errors,
	// which must still abort the sweep like other auth/transport failures.
	toolError bool
}

func (e *mcpError) Error() string { return e.message }

type readErrorKind int

const (
	readRetryable readErrorKind = iota
	readFatal
	readUnusable
)

type readError struct {
	kind    readErrorKind
	status  int
	message string
}

type authStatus int

const (
	authAuthenticated authStatus = iota
	authNeedsRefresh
	authNotAuthenticated
	authUnknown
)

func (a authStatus) label() string {
	switch a {
	case authAuthenticated:
		return "Authenticated"
	case authNeedsRefresh:
		return "Needs refresh"
	case authNotAuthenticated:
		return "Not signed in"
	default:
		return "Unavailable"
	}
}

type mcpHealth struct {
	available      bool
	version        string
	sessionPresent bool
	tokenValid     bool
	authStatus     authStatus
	err            string
}

func resolveMCPCommand() (string, []string) {
	cmd := strings.TrimSpace(os.Getenv("MSOUTLOOK_MCP_BIN"))
	if cmd == "" {
		cmd = mcpName
	}
	args := strings.Fields(os.Getenv("MSOUTLOOK_MCP_ARGS"))
	return cmd, args
}

func meetsFloor(version string) bool {
	return version != "" && compareSemver(version, mcpMinVersion) >= 0
}

type mcpLine struct {
	text string
	err  error
}

type mcpClient struct {
	cmd         *exec.Cmd
	stdin       *bufio.Writer
	stdinFile   *os.File
	lines       chan mcpLine
	nextID      int64
	initialized bool
	timeout     time.Duration
	closeOnce   sync.Once
	// mu serializes call/initialize/rpc because the JSON-RPC transport is a
	// single request/response stream keyed by ID.
	mu   sync.Mutex
	done chan struct{}
	dead atomic.Bool
}

func (c *mcpClient) alive() bool {
	return !c.dead.Load()
}

func spawnMCP(cmd string, args []string, timeout time.Duration) (*mcpClient, *mcpError) {
	child := exec.Command(cmd, args...)
	child.Stderr = nil
	stdin, err := child.StdinPipe()
	if err != nil {
		return nil, &mcpError{message: "msoutlook-mcp stdin unavailable", retryable: false}
	}
	stdout, err := child.StdoutPipe()
	if err != nil {
		return nil, &mcpError{message: "msoutlook-mcp stdout unavailable", retryable: false}
	}
	if err := child.Start(); err != nil {
		return nil, &mcpError{
			message:   fmt.Sprintf("could not start %s: %v. Install msoutlook-mcp and ensure it is on PATH.", cmd, err),
			retryable: false,
		}
	}
	c := &mcpClient{
		cmd:     child,
		stdin:   bufio.NewWriter(stdin),
		lines:   make(chan mcpLine, 4),
		nextID:  1,
		timeout: timeout,
		done:    make(chan struct{}),
	}
	go func() {
		send := func(line mcpLine) {
			select {
			case c.lines <- line:
			case <-c.done:
			}
		}
		reader := bufio.NewReader(stdout)
		for {
			line, err := reader.ReadString('\n')
			if line != "" {
				send(mcpLine{text: line})
			}
			if err != nil {
				c.dead.Store(true)
				send(mcpLine{err: err})
				return
			}
		}
	}()
	return c, nil
}

func (c *mcpClient) initialize() *mcpError {
	return c.initializeWithTimeout(c.timeout)
}

func (c *mcpClient) initializeWithTimeout(timeout time.Duration) *mcpError {
	if c.initialized {
		return nil
	}
	params := map[string]any{
		"protocolVersion": "2025-06-18",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "torbit-bridge", "version": Version},
	}
	if _, err := c.rpcWithTimeout("initialize", params, timeout); err != nil {
		return err
	}
	notif, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	if _, err := c.stdin.WriteString(string(notif) + "\n"); err != nil {
		c.dead.Store(true)
		return &mcpError{message: "write initialized notification: " + err.Error(), retryable: true}
	}
	if err := c.stdin.Flush(); err != nil {
		c.dead.Store(true)
		return &mcpError{message: "flush initialized notification: " + err.Error(), retryable: true}
	}
	c.initialized = true
	return nil
}

func (c *mcpClient) rpc(method string, params any) (any, *mcpError) {
	return c.rpcWithTimeout(method, params, c.timeout)
}

func (c *mcpClient) rpcWithTimeout(method string, params any, timeout time.Duration) (any, *mcpError) {
	if !c.alive() {
		return nil, &mcpError{
			message:   "msoutlook-mcp exited without answering (ensure msoutlook-mcp >= 0.3.0 is installed)",
			retryable: true,
		}
	}
	id := c.nextID
	c.nextID++
	req, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	if _, err := c.stdin.WriteString(string(req) + "\n"); err != nil {
		c.dead.Store(true)
		return nil, &mcpError{message: fmt.Sprintf("write %s: %v", method, err), retryable: true}
	}
	if err := c.stdin.Flush(); err != nil {
		c.dead.Store(true)
		return nil, &mcpError{message: fmt.Sprintf("flush %s: %v", method, err), retryable: true}
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case line := <-c.lines:
			if line.err != nil {
				c.dead.Store(true)
				return nil, &mcpError{
					message:   "msoutlook-mcp exited without answering (ensure msoutlook-mcp >= 0.3.0 is installed)",
					retryable: true,
				}
			}
			parsed, ok := parseRPCLine(line.text, id)
			if !ok {
				continue
			}
			return parsed.value, parsed.err
		case <-c.done:
			c.dead.Store(true)
			return nil, &mcpError{message: "msoutlook-mcp closed", retryable: true}
		case <-timer.C:
			c.dead.Store(true)
			return nil, &mcpError{message: fmt.Sprintf("msoutlook-mcp timed out on %s", method), retryable: true}
		}
	}
}

func (c *mcpClient) call(name string, args any) (any, *mcpError) {
	return c.callWithTimeout(name, args, c.timeout)
}

// callWithTimeout holds mu across initialize and the RPC so concurrent sweep
// workers serialize complete request/response transactions. initialize and
// rpcWithTimeout assume the caller holds mu.
func (c *mcpClient) callWithTimeout(name string, args any, timeout time.Duration) (any, *mcpError) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.initializeWithTimeout(timeout); err != nil {
		return nil, err
	}
	res, err := c.rpcWithTimeout("tools/call", map[string]any{"name": name, "arguments": args}, timeout)
	if err != nil {
		return nil, err
	}
	obj, _ := res.(map[string]any)
	isErr, _ := obj["isError"].(bool)
	data, ok := extractPayload(obj)
	if !ok {
		return nil, &mcpError{message: fmt.Sprintf("msoutlook-mcp returned no data for %s", name), retryable: false}
	}
	if isErr {
		return nil, classifyToolError(data)
	}
	return data, nil
}

func (c *mcpClient) close() {
	c.closeOnce.Do(func() {
		c.dead.Store(true)
		close(c.done)
		if c.cmd.Process != nil {
			_ = c.cmd.Process.Kill()
		}
		_ = c.cmd.Wait()
	})
}

type rpcParse struct {
	value any
	err   *mcpError
}

func parseRPCLine(line string, expectedID int64) (rpcParse, bool) {
	var val map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(line)), &val); err != nil {
		return rpcParse{}, false
	}
	id, ok := numberToInt64(val["id"])
	if !ok || id != expectedID {
		return rpcParse{}, false
	}
	if errObj, ok := val["error"].(map[string]any); ok {
		msg, _ := errObj["message"].(string)
		if msg == "" {
			msg = "unknown JSON-RPC error"
		}
		return rpcParse{err: &mcpError{message: "msoutlook-mcp error: " + msg, retryable: false}}, true
	}
	return rpcParse{value: val["result"]}, true
}

func numberToInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case float64:
		return int64(n), true
	case json.Number:
		i, err := n.Int64()
		return i, err == nil
	default:
		return 0, false
	}
}

func extractPayload(result map[string]any) (any, bool) {
	if sc, ok := result["structuredContent"]; ok && sc != nil {
		return sc, true
	}
	arr, ok := result["content"].([]any)
	if !ok {
		return nil, false
	}
	for _, x := range arr {
		obj, _ := x.(map[string]any)
		text, ok := obj["text"].(string)
		if !ok {
			continue
		}
		var out any
		if err := json.Unmarshal([]byte(text), &out); err == nil {
			return out, true
		}
	}
	return nil, false
}

func classifyToolError(data any) *mcpError {
	obj, _ := data.(map[string]any)
	code, _ := obj["error"].(string)
	msg, _ := obj["message"].(string)
	if msg == "" {
		msg = "msoutlook-mcp returned an error."
	}
	if code == "AUTH_REQUIRED" || code == "AUTH_EXPIRED" {
		return &mcpError{message: msg + " Run \"msoutlook login\" to sign in to Outlook.", retryable: false}
	}
	retryable, _ := obj["retryable"].(bool)
	switch code {
	case "RATE_LIMITED", "NETWORK_ERROR", "TIMEOUT", "SERVICE_UNAVAILABLE", "OUTLOOK_UNAVAILABLE":
		retryable = true
	}
	return &mcpError{message: msg, retryable: retryable, toolError: true}
}

type rawSummary struct {
	EntryID      string `json:"entry_id"`
	ReceivedTime string `json:"received_time"`
	ReceivedAt   string `json:"received_at"`
	SizeBytes    int64  `json:"size_bytes"`
}

type rawListPage struct {
	Items      []rawSummary `json:"items"`
	Truncated  bool         `json:"truncated"`
	NextCursor string       `json:"next_cursor"`
}

type rawAttachment struct {
	Name          string `json:"name"`
	Filename      string `json:"filename"`
	ContentType   string `json:"content_type"`
	MIMEType      string `json:"mime_type"`
	ContentID     string `json:"content_id"`
	IsInline      bool   `json:"is_inline"`
	DataBase64    string `json:"data_base64"`
	SkippedReason string `json:"skipped_reason"`
}

type rawDetail struct {
	EntryID          string          `json:"entry_id"`
	ReceivedTime     string          `json:"received_time"`
	ReceivedAt       string          `json:"received_at"`
	SizeBytes        int64           `json:"size_bytes"`
	Subject          string          `json:"subject"`
	SenderName       string          `json:"sender_name"`
	Sender           string          `json:"sender"`
	SenderAddress    string          `json:"sender_address"`
	SenderSMTP       string          `json:"sender_smtp"`
	To               json.RawMessage `json:"to"`
	Body             string          `json:"body"`
	BodyHTML         string          `json:"body_html"`
	HTML             string          `json:"html"`
	TransportHeaders string          `json:"transport_headers"`
	Attachments      []rawAttachment `json:"attachments"`
}

// outlookAdapter is the mail side the sweep engine needs. mcpOutlookAdapter
// is the production implementation; tests use fakes.
type outlookAdapter interface {
	list(since time.Time) ([]itemRef, *mcpError)
	read(entryID string) (*item, *readError)
	close()
}

type mcpOutlookAdapter struct {
	client *mcpClient
}

func connectMCP(timeout time.Duration) (*mcpOutlookAdapter, *mcpError) {
	cmd, args := resolveMCPCommand()
	client, err := spawnMCP(cmd, args, timeout)
	if err != nil {
		return nil, err
	}
	return &mcpOutlookAdapter{client: client}, nil
}

func (a *mcpOutlookAdapter) list(since time.Time) ([]itemRef, *mcpError) {
	seen := map[string]itemRef{}
	cursor := ""
	for {
		args := map[string]any{
			"folder":    "inbox",
			"sort":      "oldest",
			"since_iso": rfc3339Offset(since),
			"limit":     100,
		}
		if cursor != "" {
			args["cursor"] = cursor
		}
		val, err := a.client.call("list_mail", args)
		if err != nil {
			return nil, err
		}
		pageItems, truncated, next, perr := parseListPage(val, since)
		if perr != nil {
			return nil, perr
		}
		for _, it := range pageItems {
			if _, ok := seen[it.entryID]; !ok {
				seen[it.entryID] = it
			}
		}
		if !truncated || next == "" || next == cursor {
			break
		}
		cursor = next
	}
	items := make([]itemRef, 0, len(seen))
	for _, it := range seen {
		items = append(items, it)
	}
	sortItemRefs(items)
	return items, nil
}

func (a *mcpOutlookAdapter) read(entryID string) (*item, *readError) {
	val, err := a.client.call("read_mail", map[string]any{
		"entry_id":       entryID,
		"max_body_bytes": 0,
		"include_html":   true,
		"attachments":    "base64",
	})
	if err != nil {
		switch {
		case err.retryable:
			return nil, &readError{kind: readRetryable, message: err.message}
		case err.toolError:
			// An error about this specific item (not found, can't open it,
			// and so on): skip only this item, rather than wedging the
			// cursor for every item behind it.
			return nil, &readError{kind: readUnusable, status: 422, message: err.message}
		default:
			return nil, &readError{kind: readFatal, message: err.message}
		}
	}
	return parseDetail(val, entryID)
}

func (a *mcpOutlookAdapter) close() {
	a.client.close()
}

func parseListPage(val any, since time.Time) ([]itemRef, bool, string, *mcpError) {
	raw, err := json.Marshal(val)
	if err != nil {
		return nil, false, "", &mcpError{message: "invalid list_mail response: " + err.Error(), retryable: false}
	}
	var page rawListPage
	if err := json.Unmarshal(raw, &page); err != nil {
		return nil, false, "", &mcpError{message: "invalid list_mail response: " + err.Error(), retryable: false}
	}
	items := []itemRef{}
	for _, r := range page.Items {
		if r.EntryID == "" {
			continue
		}
		ts := r.ReceivedTime
		if ts == "" {
			ts = r.ReceivedAt
		}
		parsed, err := time.Parse(time.RFC3339, ts)
		if err != nil {
			parsed, err = time.Parse(time.RFC3339Nano, ts)
		}
		if err != nil {
			logf("list_mail item %s has an unparseable received time %q; skipping it", r.EntryID, ts)
			continue
		}
		received := parsed.UTC()
		if received.Before(since) {
			continue
		}
		items = append(items, itemRef{entryID: r.EntryID, receivedTime: received, size: r.SizeBytes})
	}
	return items, page.Truncated, page.NextCursor, nil
}

func parseDetail(val any, entryID string) (*item, *readError) {
	raw, err := json.Marshal(val)
	if err != nil {
		return nil, &readError{kind: readFatal, message: "invalid read_mail response: " + err.Error()}
	}
	var d rawDetail
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, &readError{kind: readFatal, message: "invalid read_mail response: " + err.Error()}
	}
	for _, a := range d.Attachments {
		if a.SkippedReason != "" {
			return nil, &readError{
				kind:    readUnusable,
				status:  413,
				message: fmt.Sprintf("msoutlook-mcp could not return all attachment bytes (%s)", a.SkippedReason),
			}
		}
	}

	received := time.Unix(0, 0).UTC()
	ts := d.ReceivedTime
	if ts == "" {
		ts = d.ReceivedAt
	}
	if t, err := time.Parse(time.RFC3339, ts); err == nil {
		received = t.UTC()
	}

	to := ""
	if len(d.To) > 0 {
		var arr []any
		var single string
		if err := json.Unmarshal(d.To, &arr); err == nil {
			nonEmpty := make([]string, 0, len(arr))
			for _, v := range arr {
				if s, ok := v.(string); ok && s != "" {
					nonEmpty = append(nonEmpty, s)
				}
			}
			to = strings.Join(nonEmpty, ", ")
		} else if err := json.Unmarshal(d.To, &single); err == nil {
			to = single
		}
	}

	atts := make([]attachment, 0, len(d.Attachments))
	for _, a := range d.Attachments {
		bytes, decErr := base64.StdEncoding.DecodeString(a.DataBase64)
		if decErr != nil {
			return nil, &readError{
				kind:    readUnusable,
				status:  422,
				message: fmt.Sprintf("msoutlook-mcp returned an undecodable attachment (%v)", decErr),
			}
		}
		name := a.Name
		if name == "" {
			name = a.Filename
		}
		if name == "" {
			name = "attachment"
		}
		mimeType := a.ContentType
		if mimeType == "" {
			mimeType = a.MIMEType
		}
		atts = append(atts, attachment{
			fileName:  name,
			mimeType:  mimeType,
			contentID: a.ContentID,
			isInline:  a.IsInline,
			bytes:     bytes,
		})
	}

	senderName := d.SenderName
	if senderName == "" {
		senderName = d.Sender
	}
	senderEmail := d.SenderSMTP
	if senderEmail == "" {
		senderEmail = d.SenderAddress
	}
	htmlBody := d.BodyHTML
	if htmlBody == "" {
		htmlBody = d.HTML
	}
	id := d.EntryID
	if id == "" {
		id = entryID
	}
	return &item{
		entryID:          id,
		receivedTime:     received,
		size:             d.SizeBytes,
		subject:          d.Subject,
		senderName:       senderName,
		senderEmail:      senderEmail,
		to:               to,
		transportHeaders: d.TransportHeaders,
		body:             d.Body,
		htmlBody:         htmlBody,
		attachments:      atts,
	}, nil
}

func readMCPHealth() mcpHealth {
	cmd, args := resolveMCPCommand()
	client, err := spawnMCP(cmd, args, 15*time.Second)
	if err != nil {
		return mcpHealth{authStatus: authUnknown, err: err.message}
	}
	health := probeMCPHealth(client)
	client.close()
	return health
}

func probeMCPHealth(client *mcpClient) mcpHealth {
	const timeout = 15 * time.Second
	healthRes, healthErr := client.callWithTimeout("health_check", map[string]any{}, timeout)
	authRes, authErr := client.callWithTimeout("outlook_status", map[string]any{}, timeout)

	if healthErr != nil || authErr != nil {
		e := healthErr
		if e == nil {
			e = authErr
		}
		return mcpHealth{authStatus: authUnknown, err: e.message}
	}
	h, _ := healthRes.(map[string]any)
	a, _ := authRes.(map[string]any)
	version, _ := h["version"].(string)
	hasSession, _ := a["has_session"].(bool)
	if !hasSession {
		hasSession, _ = h["session_present"].(bool)
	}
	tokenValid, _ := h["token_valid"].(bool)
	statusText, _ := a["status"].(string)
	status := authUnknown
	switch statusText {
	case "AUTHENTICATED":
		status = authAuthenticated
	case "NEEDS_REFRESH":
		status = authNeedsRefresh
	case "NOT_AUTHENTICATED":
		status = authNotAuthenticated
	}
	return mcpHealth{
		available:      true,
		version:        version,
		sessionPresent: hasSession,
		tokenValid:     tokenValid,
		authStatus:     status,
	}
}

// mcpSession owns one long-lived msoutlook-mcp process for the UI worker so
// auto-sync ticks and health probes reuse it instead of spawning per call.
// Callers use it from the worker goroutine only; shutdown/reset may run from
// the UI thread and synchronize through mu.
type mcpSession struct {
	mu      sync.Mutex
	timeout time.Duration
	client  *mcpClient
	closed  bool
}

func newMCPSession(timeout time.Duration) *mcpSession {
	return &mcpSession{timeout: timeout}
}

func (s *mcpSession) acquire() (*mcpClient, *mcpError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, &mcpError{message: "msoutlook-mcp session closed", retryable: false}
	}
	if s.client != nil {
		if s.client.alive() {
			return s.client, nil
		}
		old := s.client
		s.client = nil
		old.close()
	}
	cmd, args := resolveMCPCommand()
	client, err := spawnMCP(cmd, args, s.timeout)
	if err != nil {
		return nil, err
	}
	s.client = client
	return client, nil
}

func (s *mcpSession) health() mcpHealth {
	client, err := s.acquire()
	if err != nil {
		return mcpHealth{authStatus: authUnknown, err: err.message}
	}
	health := probeMCPHealth(client)
	if !client.alive() {
		s.drop(client)
	}
	return health
}

func (s *mcpSession) adapter() (*mcpOutlookAdapter, *mcpError) {
	client, err := s.acquire()
	if err != nil {
		return nil, err
	}
	return &mcpOutlookAdapter{client: client}, nil
}

func (s *mcpSession) drop(client *mcpClient) {
	s.mu.Lock()
	if s.client == client {
		s.client = nil
	}
	s.mu.Unlock()
	if client != nil {
		client.close()
	}
}

// reset closes the current process but keeps the session usable, so the next
// health probe or sweep reconnects.
func (s *mcpSession) reset() {
	s.mu.Lock()
	client := s.client
	s.client = nil
	s.mu.Unlock()
	if client != nil {
		client.close()
	}
}

// shutdown closes the current process and refuses further connections.
func (s *mcpSession) shutdown() {
	s.mu.Lock()
	s.closed = true
	client := s.client
	s.client = nil
	s.mu.Unlock()
	if client != nil {
		client.close()
	}
}
