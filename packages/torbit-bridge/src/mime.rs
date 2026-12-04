use base64::Engine as _;
use base64::engine::general_purpose::STANDARD as B64_STD;
use chrono::{DateTime, Utc};

use crate::sign::sha256_hex;

const CRLF: &str = "\r\n";

#[derive(Clone, Debug)]
pub struct Attachment {
    pub file_name: String,
    pub mime_type: String,
    pub content_id: String,
    pub is_inline: bool,
    pub bytes: Vec<u8>,
}

#[derive(Clone, Debug)]
pub struct ItemRef {
    pub entry_id: String,
    pub received_time: DateTime<Utc>,
    pub size: usize,
}

#[derive(Clone, Debug)]
pub struct Item {
    pub entry_id: String,
    pub received_time: DateTime<Utc>,
    pub size: usize,
    pub subject: String,
    pub sender_name: String,
    pub sender_email: String,
    pub to: String,
    pub transport_headers: String,
    pub body: String,
    pub html_body: String,
    pub attachments: Vec<Attachment>,
}

fn plain_ascii(s: &str) -> bool {
    s.bytes().all(|b| (0x20..=0x7e).contains(&b))
}

fn base64_lines(bytes: &[u8]) -> String {
    let enc = B64_STD.encode(bytes);
    let mut lines = Vec::new();
    for chunk in enc.as_bytes().chunks(76) {
        lines.push(std::str::from_utf8(chunk).unwrap_or_default());
    }
    lines.join(CRLF)
}

fn header_text(s: &str) -> String {
    if plain_ascii(s) {
        s.to_string()
    } else {
        format!("=?UTF-8?B?{}?=", B64_STD.encode(s.as_bytes()))
    }
}

fn header_param(name: &str, value: &str) -> String {
    let mut pct = String::new();
    for b in value.as_bytes() {
        let ch = *b as char;
        if ch.is_ascii_alphanumeric() || ch == '.' || ch == '-' || ch == '_' {
            pct.push(ch);
        } else {
            pct.push_str(&format!("%{:02X}", b));
        }
    }
    let fb: String = value
        .chars()
        .map(|c| {
            let u = c as u32;
            if (0x20..=0x7e).contains(&u) { c } else { '_' }
        })
        .collect();
    let fallback = fb.replace('\\', "_").replace('"', "'");
    if plain_ascii(value) {
        format!("{name}=\"{fallback}\"")
    } else {
        format!("{name}=\"{fallback}\"; {name}*=UTF-8''{pct}")
    }
}

struct Entity {
    headers: String,
    body: String,
}

fn multipart(subtype: &str, boundary: &str, parts: Vec<Entity>) -> Entity {
    let ps: Vec<String> = parts
        .into_iter()
        .map(|e| format!("{}{CRLF}{CRLF}{}", e.headers, e.body))
        .collect();
    let body = format!(
        "--{boundary}{CRLF}{}{CRLF}--{boundary}--",
        ps.join(&format!("{CRLF}--{boundary}{CRLF}"))
    );
    Entity {
        headers: format!("Content-Type: multipart/{subtype}; boundary=\"{boundary}\""),
        body,
    }
}

fn text_entity(subtype: &str, text: &str) -> Entity {
    Entity {
        headers: format!("Content-Type: text/{subtype}; charset=utf-8{CRLF}Content-Transfer-Encoding: base64"),
        body: base64_lines(text.as_bytes()),
    }
}

fn valid_mime_type(s: &str) -> bool {
    let Some((a, b)) = s.split_once('/') else {
        return false;
    };
    !a.is_empty() && !b.is_empty() && !b.contains('/')
}

fn attachment_entity(a: &Attachment, as_inline: bool) -> Entity {
    let name = if a.file_name.is_empty() { "attachment" } else { &a.file_name };
    let typ = if valid_mime_type(&a.mime_type) {
        a.mime_type.as_str()
    } else {
        "application/octet-stream"
    };
    let mut h = vec![
        format!("Content-Type: {typ}; {}", header_param("name", name)),
        format!(
            "Content-Disposition: {}; {}",
            if as_inline { "inline" } else { "attachment" },
            header_param("filename", name)
        ),
        "Content-Transfer-Encoding: base64".to_string(),
    ];
    if !a.content_id.is_empty() {
        let cid = a.content_id.trim_matches(|c| c == '<' || c == '>');
        h.push(format!("Content-ID: <{cid}>"));
    }
    Entity {
        headers: h.join(CRLF),
        body: base64_lines(&a.bytes),
    }
}

fn has_header(lines: &[String], name: &str) -> bool {
    let prefix = format!("{}:", name.to_ascii_lowercase());
    lines.iter().any(|l| l.to_ascii_lowercase().starts_with(&prefix))
}

/// Builds an RFC 5322 message for an Outlook item.
pub fn to_mime(it: &Item) -> Vec<u8> {
    let mut lines: Vec<String> = Vec::new();
    let rfc3339 = it.received_time.format("%Y-%m-%dT%H:%M:%SZ").to_string();
    let seed = if it.entry_id.is_empty() {
        format!("{}|{rfc3339}", it.subject)
    } else {
        it.entry_id.clone()
    };
    let seed_hash = sha256_hex(seed.as_bytes());

    if !has_header(&lines, "Date") {
        lines.push(format!("Date: {}", it.received_time.to_rfc2822().replace("+0000", "+0000")));
    }
    if !has_header(&lines, "Message-ID") {
        lines.push(format!("Message-ID: <{}@torbit-bridge.invalid>", &seed_hash[..32]));
    }
    if !has_header(&lines, "Subject") {
        lines.push(format!("Subject: {}", header_text(&it.subject)));
    }
    if !has_header(&lines, "From") {
        let addr = if it.sender_email.is_empty() {
            "unknown@torbit-bridge.invalid"
        } else {
            &it.sender_email
        };
        let from = if it.sender_name.is_empty() {
            addr.to_string()
        } else {
            let name = it.sender_name.replace('\\', "").replace('"', "");
            format!("{} <{addr}>", header_text(&format!("\"{name}\"")))
        };
        lines.push(format!("From: {from}"));
    }
    if !has_header(&lines, "To") && !it.to.is_empty() {
        lines.push(format!("To: {}", header_text(&it.to)));
    }
    lines.push("MIME-Version: 1.0".to_string());

    let has_html = !it.html_body.is_empty();
    let has_text = !it.body.is_empty();
    let mut root = if has_html && has_text {
        multipart(
            "alternative",
            &format!("=_torbit_a_{}", &seed_hash[..24]),
            vec![text_entity("plain", &it.body), text_entity("html", &it.html_body)],
        )
    } else if has_html {
        text_entity("html", &it.html_body)
    } else {
        text_entity("plain", &it.body)
    };

    let mut inline = Vec::new();
    let mut regular = Vec::new();
    for a in &it.attachments {
        if has_html && a.is_inline && !a.content_id.is_empty() {
            inline.push(a);
        } else {
            regular.push(a);
        }
    }
    if !inline.is_empty() {
        let mut parts = vec![root];
        parts.extend(inline.into_iter().map(|a| attachment_entity(a, true)));
        root = multipart("related", &format!("=_torbit_r_{}", &seed_hash[..24]), parts);
    }
    if !regular.is_empty() {
        let mut parts = vec![root];
        parts.extend(regular.into_iter().map(|a| attachment_entity(a, a.is_inline)));
        root = multipart("mixed", &format!("=_torbit_m_{}", &seed_hash[..24]), parts);
    }

    format!(
        "{}{CRLF}{}{CRLF}{CRLF}{}{CRLF}",
        lines.join(CRLF),
        root.headers,
        root.body
    )
    .into_bytes()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn builds_plain_and_multipart_mime() {
        let item = Item {
            entry_id: "e-1".into(),
            received_time: DateTime::parse_from_rfc3339("2026-04-17T12:00:00Z").unwrap().with_timezone(&Utc),
            size: 100,
            subject: "Invoice".into(),
            sender_name: "Alice".into(),
            sender_email: "alice@example.com".into(),
            to: "bob@example.com".into(),
            transport_headers: String::new(),
            body: "Hello".into(),
            html_body: "<p>Hello</p>".into(),
            attachments: vec![Attachment {
                file_name: "inv.pdf".into(),
                mime_type: "application/pdf".into(),
                content_id: String::new(),
                is_inline: false,
                bytes: b"pdf".to_vec(),
            }],
        };
        let mime = String::from_utf8(to_mime(&item)).unwrap();
        assert!(mime.contains("Subject: Invoice"));
        assert!(mime.contains("multipart/mixed"));
        assert!(mime.contains("multipart/alternative"));
        assert!(mime.contains("filename=\"inv.pdf\""));
    }
}
