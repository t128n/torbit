package main

import (
	"encoding/base64"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

const crlf = "\r\n"

type attachment struct {
	fileName  string
	mimeType  string
	contentID string
	isInline  bool
	bytes     []byte
}

type itemRef struct {
	entryID      string
	receivedTime time.Time
	size         int64
}

type item struct {
	entryID          string
	receivedTime     time.Time
	size             int64
	subject          string
	senderName       string
	senderEmail      string
	to               string
	transportHeaders string
	body             string
	htmlBody         string
	attachments      []attachment
}

func plainASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

func base64Lines(data []byte) string {
	enc := base64.StdEncoding.EncodeToString(data)
	if enc == "" {
		return ""
	}
	var lines []string
	for len(enc) > 76 {
		lines = append(lines, enc[:76])
		enc = enc[76:]
	}
	lines = append(lines, enc)
	return strings.Join(lines, crlf)
}

func headerText(s string) string {
	if plainASCII(s) {
		return s
	}
	return "=?UTF-8?B?" + base64.StdEncoding.EncodeToString([]byte(s)) + "?="
}

func headerParam(name, value string) string {
	var pct strings.Builder
	for i := 0; i < len(value); i++ {
		b := value[i]
		ch := rune(b)
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '.' || ch == '-' || ch == '_' {
			pct.WriteByte(b)
		} else {
			fmt.Fprintf(&pct, "%%%02X", b)
		}
	}
	var fb strings.Builder
	for _, r := range value {
		if r >= 0x20 && r <= 0x7e {
			fb.WriteRune(r)
		} else {
			fb.WriteByte('_')
		}
	}
	fallback := strings.ReplaceAll(fb.String(), "\\", "_")
	fallback = strings.ReplaceAll(fallback, "\"", "'")
	if plainASCII(value) {
		return fmt.Sprintf("%s=\"%s\"", name, fallback)
	}
	return fmt.Sprintf("%s=\"%s\"; %s*=UTF-8''%s", name, fallback, name, pct.String())
}

type entity struct {
	headers string
	body    string
}

func multipart(subtype, boundary string, parts []entity) entity {
	rendered := make([]string, 0, len(parts))
	for _, e := range parts {
		rendered = append(rendered, e.headers+crlf+crlf+e.body)
	}
	sep := crlf + "--" + boundary + crlf
	body := "--" + boundary + crlf + strings.Join(rendered, sep) + crlf + "--" + boundary + "--"
	return entity{
		headers: fmt.Sprintf("Content-Type: multipart/%s; boundary=\"%s\"", subtype, boundary),
		body:    body,
	}
}

func textEntity(subtype, text string) entity {
	return entity{
		headers: "Content-Type: text/" + subtype + "; charset=utf-8" + crlf + "Content-Transfer-Encoding: base64",
		body:    base64Lines([]byte(text)),
	}
}

// stripControlChars removes ASCII control characters, including CR and LF, so
// a value from the mail item can't inject extra MIME headers when it is
// inserted raw into a header line.
func stripControlChars(s string) string {
	if plainASCII(s) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if c := s[i]; c >= 0x20 && c != 0x7f {
			b.WriteByte(c)
		}
	}
	return b.String()
}

func validMIMEType(s string) bool {
	slash := strings.IndexByte(s, '/')
	if slash < 0 {
		return false
	}
	a, b := s[:slash], s[slash+1:]
	if a == "" || b == "" || strings.Contains(b, "/") {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; c < 0x20 || c == 0x7f {
			return false
		}
	}
	return true
}

func attachmentEntity(a attachment, asInline bool) entity {
	name := a.fileName
	if name == "" {
		name = "attachment"
	}
	typ := a.mimeType
	if !validMIMEType(typ) {
		typ = "application/octet-stream"
	}
	lines := []string{
		fmt.Sprintf("Content-Type: %s; %s", typ, headerParam("name", name)),
		fmt.Sprintf("Content-Disposition: %s; %s", map[bool]string{true: "inline", false: "attachment"}[asInline], headerParam("filename", name)),
		"Content-Transfer-Encoding: base64",
	}
	if cid := stripControlChars(strings.Trim(a.contentID, "<>")); cid != "" {
		lines = append(lines, fmt.Sprintf("Content-ID: <%s>", cid))
	}
	return entity{headers: strings.Join(lines, crlf), body: base64Lines(a.bytes)}
}

func hasHeader(lines []string, name string) bool {
	prefix := strings.ToLower(name) + ":"
	for _, l := range lines {
		if strings.HasPrefix(strings.ToLower(l), prefix) {
			return true
		}
	}
	return false
}

// toMIME builds an RFC 5322 message for an Outlook item.
func toMIME(it item) []byte {
	var lines []string
	rfc3339 := it.receivedTime.UTC().Format("2006-01-02T15:04:05Z")
	seed := it.entryID
	if seed == "" {
		seed = it.subject + "|" + rfc3339
	}
	seedHash := sha256Hex([]byte(seed))

	if !hasHeader(lines, "Date") {
		lines = append(lines, "Date: "+it.receivedTime.Format(time.RFC1123Z))
	}
	if !hasHeader(lines, "Message-ID") {
		lines = append(lines, fmt.Sprintf("Message-ID: <%s@torbit-bridge.invalid>", seedHash[:32]))
	}
	if !hasHeader(lines, "Subject") {
		lines = append(lines, "Subject: "+headerText(it.subject))
	}
	if !hasHeader(lines, "From") {
		addr := stripControlChars(it.senderEmail)
		if addr == "" {
			addr = "unknown@torbit-bridge.invalid"
		}
		from := addr
		if it.senderName != "" {
			name := strings.ReplaceAll(it.senderName, "\\", "")
			name = strings.ReplaceAll(name, "\"", "")
			from = headerText("\""+name+"\"") + " <" + addr + ">"
		}
		lines = append(lines, "From: "+from)
	}
	if !hasHeader(lines, "To") && it.to != "" {
		lines = append(lines, "To: "+headerText(it.to))
	}
	lines = append(lines, "MIME-Version: 1.0")

	hasHTML := it.htmlBody != ""
	hasText := it.body != ""
	var root entity
	if hasHTML && hasText {
		root = multipart("alternative", "_torbit_a_"+seedHash[:24], []entity{
			textEntity("plain", it.body),
			textEntity("html", it.htmlBody),
		})
	} else if hasHTML {
		root = textEntity("html", it.htmlBody)
	} else {
		root = textEntity("plain", it.body)
	}

	var inline, regular []attachment
	for _, a := range it.attachments {
		if hasHTML && a.isInline && a.contentID != "" {
			inline = append(inline, a)
		} else {
			regular = append(regular, a)
		}
	}
	if len(inline) > 0 {
		parts := []entity{root}
		for _, a := range inline {
			parts = append(parts, attachmentEntity(a, true))
		}
		root = multipart("related", "_torbit_r_"+seedHash[:24], parts)
	}
	if len(regular) > 0 {
		parts := []entity{root}
		for _, a := range regular {
			parts = append(parts, attachmentEntity(a, a.isInline))
		}
		root = multipart("mixed", "_torbit_m_"+seedHash[:24], parts)
	}

	return []byte(strings.Join(lines, crlf) + crlf + root.headers + crlf + crlf + root.body + crlf)
}

// validUTF8Runes counts characters the way Rust's chars().count() did, for name
// truncation.
func truncateRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	count := 0
	for i := range s {
		if count == n {
			return s[:i]
		}
		count++
	}
	return s
}
