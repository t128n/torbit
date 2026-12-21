package main

import (
	"strings"
	"testing"
	"time"
)

func sampleItem() item {
	return item{
		entryID:      "e-1",
		receivedTime: time.Date(2026, 4, 17, 12, 0, 0, 0, time.UTC),
		size:         100,
		subject:      "Invoice",
		senderName:   "Alice",
		senderEmail:  "alice@example.com",
		to:           "bob@example.com",
		body:         "Hello",
		htmlBody:     "<p>Hello</p>",
		attachments: []attachment{{
			fileName: "inv.pdf",
			mimeType: "application/pdf",
			bytes:    []byte("pdf"),
		}},
	}
}

func TestBuildsPlainAndMultipartMIME(t *testing.T) {
	mime := string(toMIME(sampleItem()))
	for _, want := range []string{
		"Subject: Invoice",
		"From: \"Alice\" <alice@example.com>",
		"multipart/mixed",
		"multipart/alternative",
		`filename="inv.pdf"`,
		"Date: Fri, 17 Apr 2026 12:00:00 +0000",
	} {
		if !strings.Contains(mime, want) {
			t.Fatalf("missing %q in\n%s", want, mime)
		}
	}
}

func TestHeaderTextAndParams(t *testing.T) {
	if headerText("Grüße") != "=?UTF-8?B?R3LDvMOfZQ==?=" {
		t.Fatalf("encoded subject: %s", headerText("Grüße"))
	}
	got := headerParam("filename", "Grüße.pdf")
	if !strings.Contains(got, "filename*=UTF-8''Gr%C3%BC%C3%9Fe.pdf") {
		t.Fatalf("param: %s", got)
	}
	if headerParam("filename", "a b.pdf") != `filename="a b.pdf"` {
		t.Fatalf("ascii param: %s", headerParam("filename", "a b.pdf"))
	}
}

func TestInlineAttachmentsBecomeRelated(t *testing.T) {
	it := sampleItem()
	it.attachments = []attachment{{
		fileName:  "logo.png",
		mimeType:  "image/png",
		contentID: "<logo1>",
		isInline:  true,
		bytes:     []byte("png"),
	}}
	mime := string(toMIME(it))
	if !strings.Contains(mime, "multipart/related") {
		t.Fatalf("expected related part:\n%s", mime)
	}
	if !strings.Contains(mime, "Content-ID: <logo1>") {
		t.Fatalf("expected content id:\n%s", mime)
	}
}

func TestValidMIMETypeRejectsControlChars(t *testing.T) {
	if !validMIMEType("text/plain") {
		t.Fatal("a normal MIME type must be valid")
	}
	if validMIMEType("text/plain\r\nX-Evil: 1") {
		t.Fatal("a MIME type with CRLF must be rejected")
	}
}

func TestFromAddressStripsInjectedHeaders(t *testing.T) {
	it := sampleItem()
	it.senderEmail = "attacker@example.com\r\nBcc: victim@example.com"
	mime := string(toMIME(it))
	if strings.Contains(mime, "\r\nBcc:") {
		t.Fatalf("sender address must not inject headers:\n%s", mime)
	}
	if !strings.Contains(mime, "attacker@example.comBcc: victim@example.com") {
		t.Fatalf("sanitized address must keep the rest of the value:\n%s", mime)
	}
}

func TestInlineAttachmentContentIDStripsControlChars(t *testing.T) {
	it := sampleItem()
	it.attachments = []attachment{{
		fileName:  "logo.png",
		mimeType:  "image/png",
		contentID: "<logo1\r\nX-Evil: 1>",
		isInline:  true,
		bytes:     []byte("png"),
	}}
	mime := string(toMIME(it))
	if strings.Contains(mime, "\r\nX-Evil:") {
		t.Fatalf("content id must not inject headers:\n%s", mime)
	}
	if !strings.Contains(mime, "Content-ID: <logo1X-Evil: 1>") {
		t.Fatalf("sanitized content id must keep the rest of the value:\n%s", mime)
	}
}

func TestAttachmentWithControlCharsInMIMETypeFallsBackSafely(t *testing.T) {
	it := sampleItem()
	it.attachments = []attachment{{
		fileName: "evil.txt",
		mimeType: "text/plain\r\nX-Evil: 1",
		bytes:    []byte("data"),
	}}
	mime := string(toMIME(it))
	if strings.Contains(mime, "\r\nX-Evil:") {
		t.Fatalf("an invalid MIME type must not inject headers:\n%s", mime)
	}
	if !strings.Contains(mime, "Content-Type: application/octet-stream") {
		t.Fatalf("expected the fallback MIME type:\n%s", mime)
	}
}

func TestBase64LinesWrapAt76(t *testing.T) {
	body := strings.Repeat("a", 100)
	out := base64Lines([]byte(body))
	for _, line := range strings.Split(out, crlf) {
		if len(line) > 76 {
			t.Fatalf("line too long: %d", len(line))
		}
	}
}
