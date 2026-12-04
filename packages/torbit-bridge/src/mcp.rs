use base64::Engine as _;
use base64::engine::general_purpose::STANDARD as B64_STD;
use chrono::{DateTime, Utc};
use serde::Deserialize;
use serde_json::{Value, json};
use std::collections::{HashMap, HashSet};
use std::env;
use std::process::Stdio;
use std::time::Duration;
use tokio::io::{AsyncBufReadExt, AsyncWriteExt, BufReader};
use tokio::process::{Child, ChildStdin, ChildStdout, Command};
use tokio::time::timeout;

use crate::mime::{Attachment, Item, ItemRef};

pub const MCP_NAME: &str = "msoutlook-mcp";
pub const MCP_MIN_VERSION: &str = "0.3.0";

#[derive(Clone, Debug)]
pub struct McpError {
    pub message: String,
    pub retryable: bool,
}

impl std::fmt::Display for McpError {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.write_str(&self.message)
    }
}

#[derive(Clone, Debug)]
pub enum ReadError {
    Retryable(String),
    Fatal(String),
    Unusable(u16, String),
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub enum AuthStatus {
    Authenticated,
    NeedsRefresh,
    NotAuthenticated,
    Unknown,
}

impl AuthStatus {
    pub fn label(&self) -> &'static str {
        match self {
            AuthStatus::Authenticated => "Authenticated",
            AuthStatus::NeedsRefresh => "Needs refresh",
            AuthStatus::NotAuthenticated => "Not signed in",
            AuthStatus::Unknown => "Unavailable",
        }
    }
}

#[derive(Clone, Debug)]
pub struct McpHealth {
    pub available: bool,
    pub version: Option<String>,
    pub session_present: bool,
    pub token_valid: bool,
    pub auth_status: AuthStatus,
    pub error: Option<String>,
}

pub fn resolve_mcp_command() -> (String, Vec<String>) {
    let cmd = env::var("MSOUTLOOK_MCP_BIN")
        .ok()
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty())
        .unwrap_or_else(|| MCP_NAME.to_string());
    let args = env::var("MSOUTLOOK_MCP_ARGS")
        .ok()
        .map(|s| s.split_whitespace().map(|a| a.to_string()).collect())
        .unwrap_or_default();
    (cmd, args)
}

pub fn compare_versions(a: &str, b: &str) -> std::cmp::Ordering {
    let parse = |s: &str| -> Vec<u64> {
        s.split('.')
            .map(|p| p.trim_start_matches('v').parse::<u64>().unwrap_or(0))
            .collect()
    };
    let va = parse(a);
    let vb = parse(b);
    let len = va.len().max(vb.len());
    for i in 0..len {
        let x = va.get(i).copied().unwrap_or(0);
        let y = vb.get(i).copied().unwrap_or(0);
        match x.cmp(&y) {
            std::cmp::Ordering::Equal => continue,
            ord => return ord,
        }
    }
    std::cmp::Ordering::Equal
}

pub fn meets_floor(version: Option<&str>) -> bool {
    matches!(version, Some(v) if compare_versions(v, MCP_MIN_VERSION) != std::cmp::Ordering::Less)
}

pub struct McpClient {
    child: Child,
    stdin: ChildStdin,
    stdout: BufReader<ChildStdout>,
    next_id: i64,
    initialized: bool,
    timeout: Duration,
}

impl McpClient {
    pub fn spawn(cmd: &str, args: &[String], timeout_dur: Duration) -> Result<Self, McpError> {
        let mut child = Command::new(cmd)
            .args(args)
            .stdin(Stdio::piped())
            .stdout(Stdio::piped())
            .stderr(Stdio::null())
            .spawn()
            .map_err(|e| McpError {
                message: format!("could not start {cmd}: {e}. Install msoutlook-mcp and ensure it is on PATH."),
                retryable: false,
            })?;
        let stdin = child.stdin.take().ok_or_else(|| McpError {
            message: "msoutlook-mcp stdin unavailable".into(),
            retryable: false,
        })?;
        let stdout = child.stdout.take().ok_or_else(|| McpError {
            message: "msoutlook-mcp stdout unavailable".into(),
            retryable: false,
        })?;
        Ok(Self {
            child,
            stdin,
            stdout: BufReader::new(stdout),
            next_id: 1,
            initialized: false,
            timeout: timeout_dur,
        })
    }

    async fn initialize(&mut self) -> Result<(), McpError> {
        if self.initialized {
            return Ok(());
        }
        let _ = self
            .rpc(
                "initialize",
                json!({
                    "protocolVersion": "2025-06-18",
                    "capabilities": {},
                    "clientInfo": { "name": "torbit-bridge", "version": env!("CARGO_PKG_VERSION") }
                }),
            )
            .await?;
        let notif = serde_json::to_string(&json!({
            "jsonrpc": "2.0",
            "method": "notifications/initialized"
        }))
        .unwrap();
        self.stdin
            .write_all(format!("{notif}\n").as_bytes())
            .await
            .map_err(|e| McpError {
                message: format!("write initialized notification: {e}"),
                retryable: true,
            })?;
        self.stdin.flush().await.map_err(|e| McpError {
            message: format!("flush initialized notification: {e}"),
            retryable: true,
        })?;
        self.initialized = true;
        Ok(())
    }

    async fn rpc(&mut self, method: &str, params: Value) -> Result<Value, McpError> {
        let id = self.next_id;
        self.next_id += 1;
        let req = serde_json::to_string(&json!({
            "jsonrpc": "2.0",
            "id": id,
            "method": method,
            "params": params
        }))
        .unwrap();
        self.stdin
            .write_all(format!("{req}\n").as_bytes())
            .await
            .map_err(|e| McpError {
                message: format!("write {method}: {e}"),
                retryable: true,
            })?;
        self.stdin.flush().await.map_err(|e| McpError {
            message: format!("flush {method}: {e}"),
            retryable: true,
        })?;

        let deadline = self.timeout;
        let read_fut = async {
            let mut line = String::new();
            loop {
                line.clear();
                let n = self.stdout.read_line(&mut line).await.map_err(|e| McpError {
                    message: format!("read {method}: {e}"),
                    retryable: true,
                })?;
                if n == 0 {
                    return Err(McpError {
                        message: "msoutlook-mcp exited without answering (ensure msoutlook-mcp >= 0.3.0 is installed)".into(),
                        retryable: true,
                    });
                }
                let Ok(val) = serde_json::from_str::<Value>(line.trim()) else {
                    continue;
                };
                if val.get("id").and_then(|v| v.as_i64()) != Some(id) {
                    continue;
                }
                if let Some(err) = val.get("error") {
                    let msg = err
                        .get("message")
                        .and_then(|v| v.as_str())
                        .unwrap_or("unknown JSON-RPC error");
                    return Err(McpError {
                        message: format!("msoutlook-mcp error: {msg}"),
                        retryable: false,
                    });
                }
                return Ok(val.get("result").cloned().unwrap_or(Value::Null));
            }
        };

        timeout(deadline, read_fut).await.map_err(|_| McpError {
            message: format!("msoutlook-mcp timed out on {method}"),
            retryable: true,
        })?
    }

    pub async fn call(&mut self, name: &str, args: Value) -> Result<Value, McpError> {
        self.initialize().await?;
        let res = self
            .rpc("tools/call", json!({ "name": name, "arguments": args }))
            .await?;
        let is_err = res.get("isError").and_then(|v| v.as_bool()).unwrap_or(false);
        let data = extract_payload(&res).ok_or_else(|| McpError {
            message: format!("msoutlook-mcp returned no data for {name}"),
            retryable: false,
        })?;
        if is_err {
            return Err(classify_tool_error(&data));
        }
        Ok(data)
    }

    pub async fn close(mut self) {
        let _ = self.child.kill().await;
    }
}

fn extract_payload(result: &Value) -> Option<Value> {
    if let Some(sc) = result.get("structuredContent") {
        if !sc.is_null() {
            return Some(sc.clone());
        }
    }
    let text = result
        .get("content")
        .and_then(|c| c.as_array())
        .and_then(|arr| arr.iter().find_map(|x| x.get("text").and_then(|t| t.as_str())))?;
    serde_json::from_str(text).ok()
}

fn classify_tool_error(data: &Value) -> McpError {
    let code = data.get("error").and_then(|v| v.as_str()).unwrap_or("");
    let msg = data
        .get("message")
        .and_then(|v| v.as_str())
        .filter(|s| !s.is_empty())
        .unwrap_or("msoutlook-mcp returned an error.");
    if code == "AUTH_REQUIRED" || code == "AUTH_EXPIRED" {
        return McpError {
            message: format!("{msg} Run \"msoutlook login\" to sign in to Outlook."),
            retryable: false,
        };
    }
    let retryable = data.get("retryable").and_then(|v| v.as_bool()).unwrap_or(false)
        || matches!(
            code,
            "RATE_LIMITED" | "NETWORK_ERROR" | "TIMEOUT" | "SERVICE_UNAVAILABLE" | "OUTLOOK_UNAVAILABLE"
        );
    McpError {
        message: msg.to_string(),
        retryable,
    }
}

#[derive(Deserialize)]
struct RawSummary {
    entry_id: Option<String>,
    received_time: Option<String>,
    received_at: Option<String>,
    size_bytes: Option<usize>,
}

#[derive(Deserialize)]
struct RawListPage {
    items: Option<Vec<RawSummary>>,
    truncated: Option<bool>,
    next_cursor: Option<String>,
}

#[derive(Deserialize)]
struct RawAttachment {
    name: Option<String>,
    filename: Option<String>,
    content_type: Option<String>,
    mime_type: Option<String>,
    content_id: Option<String>,
    is_inline: Option<bool>,
    data_base64: Option<String>,
    skipped_reason: Option<String>,
}

#[derive(Deserialize)]
struct RawDetail {
    entry_id: Option<String>,
    received_time: Option<String>,
    received_at: Option<String>,
    size_bytes: Option<usize>,
    subject: Option<String>,
    sender_name: Option<String>,
    sender: Option<String>,
    sender_address: Option<String>,
    sender_smtp: Option<String>,
    to: Option<Value>,
    body: Option<String>,
    body_html: Option<String>,
    html: Option<String>,
    transport_headers: Option<String>,
    attachments: Option<Vec<RawAttachment>>,
}

pub struct McpOutlookAdapter {
    client: McpClient,
}

impl McpOutlookAdapter {
    pub fn connect(timeout_dur: Duration) -> Result<Self, McpError> {
        let (cmd, args) = resolve_mcp_command();
        let client = McpClient::spawn(&cmd, &args, timeout_dur)?;
        Ok(Self { client })
    }

    pub async fn list(&mut self, since: DateTime<Utc>) -> Result<Vec<ItemRef>, McpError> {
        let mut seen: HashMap<String, ItemRef> = HashMap::new();
        let mut cursor: Option<String> = None;

        loop {
            let mut args = json!({
                "folder": "inbox",
                "sort": "oldest",
                "since_iso": since.to_rfc3339(),
                "limit": 100
            });
            if let Some(c) = &cursor {
                args["cursor"] = Value::String(c.clone());
            }

            let val = self.client.call("list_mail", args).await?;
            let page: RawListPage = serde_json::from_value(val).map_err(|e| McpError {
                message: format!("invalid list_mail response: {e}"),
                retryable: false,
            })?;

            for raw in page.items.unwrap_or_default() {
                let Some(entry_id) = raw.entry_id.filter(|s| !s.is_empty()) else {
                    continue;
                };
                let Some(ts) = raw.received_time.or(raw.received_at) else {
                    continue;
                };
                let Ok(dt) = DateTime::parse_from_rfc3339(&ts) else {
                    continue;
                };
                let received_time = dt.with_timezone(&Utc);
                if received_time < since {
                    continue;
                }
                seen.entry(entry_id.clone()).or_insert(ItemRef {
                    entry_id,
                    received_time,
                    size: raw.size_bytes.unwrap_or(0),
                });
            }

            let truncated = page.truncated.unwrap_or(false);
            let next = page.next_cursor.filter(|s| !s.is_empty());
            if !truncated || next.is_none() || next == cursor {
                break;
            }
            cursor = next;
        }

        let mut items: Vec<ItemRef> = seen.into_values().collect();
        items.sort_by_key(|it| it.received_time);
        Ok(items)
    }

    pub async fn read(&mut self, entry_id: &str) -> Result<Item, ReadError> {
        let val = self
            .client
            .call(
                "read_mail",
                json!({
                    "entry_id": entry_id,
                    "max_body_bytes": 0,
                    "include_html": true,
                    "attachments": "base64"
                }),
            )
            .await
            .map_err(|e| {
                if e.retryable {
                    ReadError::Retryable(e.message)
                } else {
                    ReadError::Fatal(e.message)
                }
            })?;

        let raw: RawDetail = serde_json::from_value(val)
            .map_err(|e| ReadError::Fatal(format!("invalid read_mail response: {e}")))?;

        let raw_atts = raw.attachments.unwrap_or_default();
        if let Some(skipped) = raw_atts.iter().find_map(|a| a.skipped_reason.as_deref()) {
            return Err(ReadError::Unusable(
                413,
                format!("msoutlook-mcp could not return all attachment bytes ({skipped})"),
            ));
        }

        let received_time = raw
            .received_time
            .or(raw.received_at)
            .and_then(|s| DateTime::parse_from_rfc3339(&s).ok())
            .map(|d| d.with_timezone(&Utc))
            .unwrap_or_else(|| DateTime::<Utc>::from_timestamp(0, 0).unwrap());

        let to = match raw.to {
            Some(Value::Array(arr)) => arr
                .into_iter()
                .filter_map(|v| v.as_str().map(|s| s.to_string()))
                .filter(|s| !s.is_empty())
                .collect::<Vec<_>>()
                .join(", "),
            Some(Value::String(s)) => s,
            _ => String::new(),
        };

        let attachments = raw_atts
            .into_iter()
            .map(|a| {
                let bytes = a
                    .data_base64
                    .as_deref()
                    .and_then(|b| B64_STD.decode(b).ok())
                    .unwrap_or_default();
                Attachment {
                    file_name: a.name.or(a.filename).filter(|s| !s.is_empty()).unwrap_or_else(|| "attachment".into()),
                    mime_type: a.content_type.or(a.mime_type).unwrap_or_default(),
                    content_id: a.content_id.unwrap_or_default(),
                    is_inline: a.is_inline.unwrap_or(false),
                    bytes,
                }
            })
            .collect();

        Ok(Item {
            entry_id: raw.entry_id.unwrap_or_else(|| entry_id.to_string()),
            received_time,
            size: raw.size_bytes.unwrap_or(0),
            subject: raw.subject.unwrap_or_default(),
            sender_name: raw.sender_name.or(raw.sender).unwrap_or_default(),
            sender_email: raw.sender_smtp.or(raw.sender_address).unwrap_or_default(),
            to,
            transport_headers: raw.transport_headers.unwrap_or_default(),
            body: raw.body.unwrap_or_default(),
            html_body: raw.body_html.or(raw.html).unwrap_or_default(),
            attachments,
        })
    }

    pub async fn close(self) {
        self.client.close().await;
    }
}

pub async fn read_mcp_health() -> McpHealth {
    let (cmd, args) = resolve_mcp_command();
    let mut client = match McpClient::spawn(&cmd, &args, Duration::from_secs(15)) {
        Ok(c) => c,
        Err(e) => {
            return McpHealth {
                available: false,
                version: None,
                session_present: false,
                token_valid: false,
                auth_status: AuthStatus::Unknown,
                error: Some(e.message),
            };
        }
    };

    let health_res = client.call("health_check", json!({})).await;
    let auth_res = client.call("outlook_status", json!({})).await;
    client.close().await;

    match (health_res, auth_res) {
        (Ok(h), Ok(a)) => {
            let version = h.get("version").and_then(|v| v.as_str()).map(|s| s.to_string());
            let session_present = a
                .get("has_session")
                .or_else(|| h.get("session_present"))
                .and_then(|v| v.as_bool())
                .unwrap_or(false);
            let token_valid = h.get("token_valid").and_then(|v| v.as_bool()).unwrap_or(false);
            let auth_status = match a.get("status").and_then(|v| v.as_str()) {
                Some("AUTHENTICATED") => AuthStatus::Authenticated,
                Some("NEEDS_REFRESH") => AuthStatus::NeedsRefresh,
                Some("NOT_AUTHENTICATED") => AuthStatus::NotAuthenticated,
                _ => AuthStatus::Unknown,
            };
            McpHealth {
                available: true,
                version,
                session_present,
                token_valid,
                auth_status,
                error: None,
            }
        }
        (Err(e), _) | (_, Err(e)) => McpHealth {
            available: false,
            version: None,
            session_present: false,
            token_valid: false,
            auth_status: AuthStatus::Unknown,
            error: Some(e.message),
        },
    }
}

#[allow(dead_code)]
fn _unused_hashset_check(_: HashSet<String>) {}
