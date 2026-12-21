package main

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// maxDownloadBytes bounds the upgrade asset and checksum downloads so a
// misbehaving or malicious server can't make the bridge buffer an unbounded
// response in memory.
const maxDownloadBytes = 200 << 20

// reply is one HTTP answer the bridge cares about.
type reply struct {
	status int
	body   string
	date   *time.Time
	err    error
}

type httpClient struct {
	client     *http.Client
	downloader *http.Client
}

func newHTTPClient() (*httpClient, error) {
	noRedirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &httpClient{
		client: &http.Client{
			Timeout:       60 * time.Second,
			CheckRedirect: noRedirect,
		},
		downloader: &http.Client{Timeout: 120 * time.Second},
	}, nil
}

func (h *httpClient) downloadBytes(rawURL string) ([]byte, error) {
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", rawURL, err)
	}
	req.Header.Set("User-Agent", "torbit-bridge")
	res, err := h.downloader.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", rawURL, err)
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return nil, fmt.Errorf("download %s returned HTTP %d", rawURL, res.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxDownloadBytes))
	if err != nil {
		return nil, fmt.Errorf("read response from %s: %w", rawURL, err)
	}
	return body, nil
}

func (h *httpClient) request(method, rawURL string, headers map[string]string, contentType string, body []byte) reply {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, rawURL, reader)
	if err != nil {
		return reply{err: err}
	}
	req.Header.Set("User-Agent", "torbit-bridge")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	res, err := h.client.Do(req)
	if err != nil {
		return reply{err: err}
	}
	defer res.Body.Close()
	out := reply{status: res.StatusCode, date: parseHTTPDate(res.Header.Get("Date"))}
	data, readErr := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	out.body = string(data)
	out.err = readErr
	return out
}

func parseHTTPDate(raw string) *time.Time {
	if raw == "" {
		return nil
	}
	layouts := []string{
		http.TimeFormat,
		time.RFC1123Z,
		time.RFC1123,
		time.RFC822Z,
		time.RFC822,
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, raw); err == nil {
			u := t.UTC()
			return &u
		}
	}
	return nil
}

func assertServerURL(server string) error {
	u, err := url.Parse(server)
	if err != nil || u.Hostname() == "" {
		return fmt.Errorf("server must be a full URL such as https://torbit.example.com")
	}
	if u.Scheme == "https" {
		return nil
	}
	if u.Scheme == "http" {
		host := strings.Trim(u.Hostname(), "[]")
		if strings.EqualFold(host, "localhost") {
			return nil
		}
		if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
			return nil
		}
	}
	return fmt.Errorf("server must use https (http only for localhost)")
}

// Outcome is what a delivery attempt means for the next attempt.
type Outcome int

const (
	outcomeDelivered Outcome = iota
	outcomeRetry
	outcomePermanent
	// outcomeAbort is a 401 that is not device_revoked: a bad signature or a
	// timestamp outside the window, which clock skew between this machine and
	// Orbit can cause for every item. It must not permanently skip mail, so
	// sendItemWithLog turns it into an error that aborts the whole sweep.
	outcomeAbort
)

func (o Outcome) String() string {
	switch o {
	case outcomeDelivered:
		return "Delivered"
	case outcomeRetry:
		return "Retry"
	case outcomeAbort:
		return "Abort"
	default:
		return "Permanent"
	}
}

type sendResult struct {
	outcome Outcome
	status  int
	reason  string
}

func result(outcome Outcome, status int, reason string) sendResult {
	return sendResult{outcome: outcome, status: status, reason: reason}
}

func sendMessage(h *httpClient, cfg *Config, signer *p256Signer, mime []byte) sendResult {
	if len(mime) > MaxBodyBytes {
		return result(outcomePermanent, 413, "Message is larger than 2 MiB.")
	}
	headers := requestHeaders(cfg.DeviceID, mime, signer, "", "")
	endpoint := fmt.Sprintf("%s/api/v1/mail/inbound/bridge/%s", strings.TrimRight(cfg.Server, "/"), cfg.DeviceID)
	rep := h.request(http.MethodPost, endpoint, headers, "message/rfc822", mime)
	switch {
	case rep.status == 200:
		return result(outcomeDelivered, rep.status, "")
	case rep.status == 0 || rep.status >= 500 || rep.status == 429 || rep.status == 408:
		return result(outcomeRetry, rep.status, "Orbit or the network is not available; try again later.")
	case rep.status == 401 && strings.Contains(rep.body, "device_revoked"):
		return result(outcomePermanent, rep.status, "This device was revoked in Orbit. Run: torbit-bridge setup --force")
	case rep.status == 401:
		return result(outcomeAbort, rep.status, "Orbit rejected the signature or timestamp (401); check for clock skew between this machine and Orbit.")
	case rep.status == 404:
		return result(outcomePermanent, rep.status, "Orbit rejected this device. It may be revoked; enroll again.")
	case rep.status == 413:
		return result(outcomePermanent, rep.status, "Message is too large for Orbit.")
	}
	return result(outcomePermanent, rep.status, fmt.Sprintf("Orbit answered %d.", rep.status))
}

type itemReader interface {
	read(entryID string) (*item, *readError)
}

func sendItem(h *httpClient, cfg *Config, signer *p256Signer, ref itemRef, adapter itemReader) (sendResult, error) {
	return sendItemWithLog(h, cfg, signer, ref, adapter, logf)
}

func sendItemWithLog(h *httpClient, cfg *Config, signer *p256Signer, ref itemRef, adapter itemReader, log func(string, ...any)) (sendResult, error) {
	if ref.size > MaxBodyBytes {
		log("item %s -> Permanent (413, too large)", ref.entryID)
		return result(outcomePermanent, 413, "Message is larger than 2 MiB."), nil
	}
	item, readErr := adapter.read(ref.entryID)
	if readErr != nil {
		switch readErr.kind {
		case readUnusable:
			log("item %s -> Permanent (%d, %s)", ref.entryID, readErr.status, readErr.message)
			return result(outcomePermanent, readErr.status, readErr.message), nil
		case readFatal:
			log("item %s -> sweep failed (%s)", ref.entryID, readErr.message)
			return sendResult{}, fmt.Errorf("%s", readErr.message)
		default:
			log("item %s -> Retry (%s)", ref.entryID, readErr.message)
			return result(outcomeRetry, 0, "Could not read item: "+readErr.message), nil
		}
	}
	mime := toMIME(*item)
	r := sendMessage(h, cfg, signer, mime)
	if r.outcome == outcomeAbort {
		log("item %s -> sweep aborted (%s)", ref.entryID, r.reason)
		return sendResult{}, fmt.Errorf("%s", r.reason)
	}
	log("item %s -> %s (%d)", ref.entryID, r.outcome, r.status)
	return r, nil
}
