use chrono::{DateTime, Utc};
use reqwest::Client;
use std::collections::HashMap;
use std::net::IpAddr;
use std::time::Duration;
use url::Url;

use crate::mcp::{McpOutlookAdapter, ReadError};
use crate::mime::{ItemRef, to_mime};
use crate::sign::{MAX_BODY_BYTES, P256Signer, request_headers};
use crate::state::{Config, logf};

#[derive(Clone, Debug)]
pub struct Reply {
    pub status: u16,
    pub body: String,
    pub date: Option<DateTime<Utc>>,
    pub err: Option<String>,
}

#[derive(Clone)]
pub struct Http {
    client: Client,
    #[cfg_attr(not(target_os = "windows"), allow(dead_code))]
    download_client: Client,
}

impl Http {
    pub fn new() -> Result<Self, String> {
        let client = Client::builder()
            .user_agent("torbit-bridge")
            .redirect(reqwest::redirect::Policy::none())
            .timeout(Duration::from_secs(60))
            .build()
            .map_err(|e| format!("build http client: {e}"))?;
        let download_client = Client::builder()
            .user_agent("torbit-bridge")
            .timeout(Duration::from_secs(120))
            .build()
            .map_err(|e| format!("build download http client: {e}"))?;
        Ok(Self {
            client,
            download_client,
        })
    }

    #[cfg_attr(not(target_os = "windows"), allow(dead_code))]
    pub async fn download_bytes(&self, url: &str) -> Result<Vec<u8>, String> {
        let res = self
            .download_client
            .get(url)
            .send()
            .await
            .map_err(|e| format!("download {url}: {e}"))?;
        let status = res.status();
        if !status.is_success() {
            return Err(format!("download {url} returned HTTP {}", status.as_u16()));
        }
        let bytes = res
            .bytes()
            .await
            .map_err(|e| format!("read response from {url}: {e}"))?;
        Ok(bytes.to_vec())
    }

    pub async fn request(
        &self,
        method: reqwest::Method,
        url: &str,
        headers: HashMap<String, String>,
        content_type: Option<&str>,
        body: Option<Vec<u8>>,
    ) -> Reply {
        let mut req = self.client.request(method, url);
        for (k, v) in headers {
            req = req.header(&k, v);
        }
        if let Some(ct) = content_type {
            req = req.header("Content-Type", ct);
        }
        if let Some(b) = body {
            req = req.body(b);
        }
        match req.send().await {
            Ok(res) => {
                let status = res.status().as_u16();
                let date = res
                    .headers()
                    .get("date")
                    .and_then(|v| v.to_str().ok())
                    .and_then(|s| DateTime::parse_from_rfc2822(s).ok())
                    .map(|d| d.with_timezone(&Utc));
                let body = res.text().await.unwrap_or_default();
                let body = if body.len() > (1 << 20) {
                    body[..(1 << 20)].to_string()
                } else {
                    body
                };
                Reply {
                    status,
                    body,
                    date,
                    err: None,
                }
            }
            Err(e) => Reply {
                status: 0,
                body: String::new(),
                date: None,
                err: Some(e.to_string()),
            },
        }
    }
}

pub fn assert_server_url(server: &str) -> Result<(), String> {
    let u = Url::parse(server).map_err(|_| "server must be a full URL such as https://torbit.example.com".to_string())?;
    let host = u.host_str().ok_or_else(|| "server must be a full URL such as https://torbit.example.com".to_string())?;
    if u.scheme() == "https" {
        return Ok(());
    }
    if u.scheme() == "http" {
        let h = host.trim_start_matches('[').trim_end_matches(']');
        if h.eq_ignore_ascii_case("localhost") {
            return Ok(());
        }
        if let Ok(ip) = h.parse::<IpAddr>() {
            if ip.is_loopback() {
                return Ok(());
            }
        }
    }
    Err("server must use https (http only for localhost)".to_string())
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Outcome {
    Delivered,
    Retry,
    Permanent,
}

#[derive(Clone, Debug)]
pub struct SendResult {
    pub outcome: Outcome,
    pub status: u16,
    pub reason: String,
}

fn res(outcome: Outcome, status: u16, reason: impl Into<String>) -> SendResult {
    SendResult {
        outcome,
        status,
        reason: reason.into(),
    }
}

pub async fn send_message(http: &Http, cfg: &Config, signer: &P256Signer, mime: Vec<u8>) -> SendResult {
    if mime.len() > MAX_BODY_BYTES {
        return res(Outcome::Permanent, 413, "Message is larger than 2 MiB.");
    }
    let headers = request_headers(&cfg.device_id, &mime, signer, None, None);
    let url = format!(
        "{}/api/v1/mail/inbound/bridge/{}",
        cfg.server.trim_end_matches('/'),
        cfg.device_id
    );
    let reply = http
        .request(reqwest::Method::POST, &url, headers, Some("message/rfc822"), Some(mime))
        .await;
    let s = reply.status;
    if s == 200 {
        return res(Outcome::Delivered, s, "");
    }
    if s == 0 || s >= 500 || s == 429 || s == 408 {
        return res(Outcome::Retry, s, "Orbit or the network is not available; try again later.");
    }
    if s == 401 && reply.body.contains("device_revoked") {
        return res(Outcome::Permanent, s, "This device was revoked in Orbit. Run: torbit-bridge setup --force");
    }
    if s == 401 || s == 404 {
        return res(Outcome::Permanent, s, "Orbit rejected this device. It may be revoked; enroll again.");
    }
    if s == 413 {
        return res(Outcome::Permanent, s, "Message is too large for Orbit.");
    }
    res(Outcome::Permanent, s, format!("Orbit answered {s}."))
}

pub async fn send_item(
    http: &Http,
    cfg: &Config,
    signer: &P256Signer,
    item_ref: &ItemRef,
    adapter: &mut McpOutlookAdapter,
) -> Result<SendResult, String> {
    if item_ref.size > MAX_BODY_BYTES {
        logf(&format!("item {} -> Permanent (413, too large)", item_ref.entry_id));
        return Ok(res(Outcome::Permanent, 413, "Message is larger than 2 MiB."));
    }
    let mime = match adapter.read(&item_ref.entry_id).await {
        Ok(item) => to_mime(&item),
        Err(ReadError::Unusable(status, msg)) => {
            logf(&format!("item {} -> Permanent ({status}, {msg})", item_ref.entry_id));
            return Ok(res(Outcome::Permanent, status, msg));
        }
        Err(ReadError::Fatal(msg)) => {
            logf(&format!("item {} -> sweep failed ({msg})", item_ref.entry_id));
            return Err(msg);
        }
        Err(ReadError::Retryable(msg)) => {
            logf(&format!("item {} -> Retry ({msg})", item_ref.entry_id));
            return Ok(res(Outcome::Retry, 0, format!("Could not read item: {msg}")));
        }
    };
    let r = send_message(http, cfg, signer, mime).await;
    logf(&format!("item {} -> {:?} ({})", item_ref.entry_id, r.outcome, r.status));
    Ok(r)
}
