use chrono::Utc;
use std::collections::HashMap;
use std::fs;

use crate::http::{Http, assert_server_url};
use crate::mcp::{AuthStatus, MCP_MIN_VERSION, MCP_NAME, meets_floor, read_mcp_health};
use crate::sign::{FileKeyStore, verify_p1363};
use crate::state::{OutcomeKind, data_dir, parse_time, read_config, read_state};

#[derive(Clone, Debug, PartialEq, Eq)]
pub enum CheckLevel {
    Ok,
    Warn,
    Fail,
}

#[derive(Clone, Debug)]
pub struct DoctorCheck {
    pub name: String,
    pub level: CheckLevel,
    pub detail: String,
    pub hint: String,
}

pub fn worst(checks: &[DoctorCheck]) -> CheckLevel {
    if checks.iter().any(|c| c.level == CheckLevel::Fail) {
        CheckLevel::Fail
    } else if checks.iter().any(|c| c.level == CheckLevel::Warn) {
        CheckLevel::Warn
    } else {
        CheckLevel::Ok
    }
}

pub async fn diagnose(http: &Http) -> Vec<DoctorCheck> {
    let mut out = Vec::new();
    let mut add = |name: &str, level: CheckLevel, detail: String, hint: &str| {
        out.push(DoctorCheck {
            name: name.to_string(),
            level,
            detail,
            hint: hint.to_string(),
        });
    };

    // 1. msoutlook-mcp stdio server & Outlook auth
    let mcp = read_mcp_health().await;
    if !mcp.available {
        add(
            MCP_NAME,
            CheckLevel::Fail,
            mcp.error.unwrap_or_else(|| "not available".into()),
            "Install msoutlook-mcp >= 0.3.0 (mise use -g github:t128n/msoutlook-mcp), then run: msoutlook login",
        );
    } else {
        let ver = mcp.version.as_deref().unwrap_or("unknown");
        if meets_floor(mcp.version.as_deref()) {
            add(MCP_NAME, CheckLevel::Ok, format!("v{ver} (stdio MCP)"), "");
        } else {
            add(
                MCP_NAME,
                CheckLevel::Fail,
                format!("v{ver} is older than required {MCP_MIN_VERSION}"),
                "Update msoutlook-mcp: mise use -g github:t128n/msoutlook-mcp@latest",
            );
        }
        match mcp.auth_status {
            AuthStatus::Authenticated => add("Outlook auth", CheckLevel::Ok, "Authenticated".into(), ""),
            AuthStatus::NeedsRefresh if mcp.session_present => add(
                "Outlook auth",
                CheckLevel::Warn,
                "Token needs refresh (session present)".into(),
                "Refreshes automatically on next call, or run: msoutlook login",
            ),
            _ => add(
                "Outlook auth",
                CheckLevel::Fail,
                format!("Not authenticated ({})", mcp.auth_status.label()),
                "Run: msoutlook login",
            ),
        }
    }

    // 2. Bridge folder
    let dir = match data_dir() {
        Ok(d) => d,
        Err(e) => {
            add("Bridge folder", CheckLevel::Fail, e, "Set TORBIT_BRIDGE_HOME to a writable directory.");
            return out;
        }
    };
    let probe = dir.join(".doctor");
    match fs::write(&probe, b"x") {
        Ok(()) => {
            let _ = fs::remove_file(&probe);
            add("Bridge folder", CheckLevel::Ok, dir.display().to_string(), "");
        }
        Err(e) => {
            add("Bridge folder", CheckLevel::Fail, format!("{}: {e}", dir.display()), "Make the folder writable.");
        }
    }

    // 3. Enrollment
    let cfg = match read_config() {
        Ok(Some(c)) => c,
        Ok(None) => {
            add("Enrollment", CheckLevel::Fail, "this computer is not enrolled".into(), "Run: torbit-bridge setup");
            return out;
        }
        Err(e) => {
            add("Enrollment", CheckLevel::Fail, e, "Delete damaged config.json and run: torbit-bridge setup --force");
            return out;
        }
    };
    add(
        "Enrollment",
        CheckLevel::Ok,
        format!("device {} delivers to {}", cfg.device_id, cfg.address),
        "",
    );

    if let Err(e) = assert_server_url(&cfg.server) {
        add("Server URL", CheckLevel::Fail, format!("{}: {e}", cfg.server), "Enroll again with https URL.");
    }

    // 4. Signing key
    match FileKeyStore::open_default() {
        Ok(ks) => match (ks.public_key(&cfg.key_name), ks.open(&cfg.key_name)) {
            (Ok(spki), Ok(signer)) => {
                let msg = b"torbit-bridge doctor";
                let sig = signer.sign(msg);
                if verify_p1363(&spki, msg, &sig) {
                    add("Signing key", CheckLevel::Ok, format!("{}, signs and verifies", cfg.key_provider), "");
                } else {
                    add("Signing key", CheckLevel::Fail, "signature verification failed".into(), "Run: torbit-bridge setup --force");
                }
            }
            (Err(e), _) | (_, Err(e)) => {
                add("Signing key", CheckLevel::Fail, format!("{} missing: {e}", cfg.key_name), "Run: torbit-bridge setup --force");
            }
        },
        Err(e) => add("Signing key", CheckLevel::Fail, e, "Check bridge folder permissions."),
    }

    // 5. Orbit server + clock skew
    let live_url = format!("{}/health/live", cfg.server.trim_end_matches('/'));
    let res = http.request(reqwest::Method::GET, &live_url, HashMap::new(), None, None).await;
    if res.status == 0 {
        add("Orbit server", CheckLevel::Fail, format!("{} unreachable: {}", cfg.server, res.err.unwrap_or_default()), "Check server URL and network.");
    } else if res.status != 200 {
        add("Orbit server", CheckLevel::Warn, format!("{} answered {} on /health/live", cfg.server, res.status), "Check Orbit service health.");
    } else {
        add("Orbit server", CheckLevel::Ok, format!("{} is reachable", cfg.server), "");
    }
    if let Some(d) = res.date {
        let skew = (Utc::now() - d).num_seconds().abs();
        if skew > 240 {
            add("System clock", CheckLevel::Fail, format!("{skew}s off from Orbit"), "Sync system clock (signatures reject >300s skew).");
        } else {
            add("System clock", CheckLevel::Ok, format!("skew {skew}s"), "");
        }
    }

    // 6. Delivery state
    if let Ok(st) = read_state() {
        let skipped = st.items.values().filter(|r| r.outcome == OutcomeKind::Skipped).count();
        let delivered = st.items.len() - skipped;
        if skipped > 0 {
            add("Delivery", CheckLevel::Warn, format!("{skipped} skipped, {} pending", st.pending.len()), "See bridge.log.");
        } else if !st.pending.is_empty() {
            add("Delivery", CheckLevel::Warn, format!("{} item(s) waiting to retry", st.pending.len()), "Next sweep will retry.");
        } else {
            add("Delivery", CheckLevel::Ok, format!("no items waiting; {delivered} delivered"), "");
        }

        if let Some(last) = parse_time(st.last_run.as_deref()) {
            let age = (Utc::now() - last).num_seconds().max(0);
            if age > 1800 {
                add("Last run", CheckLevel::Warn, format!("{age}s ago"), "Start the bridge: torbit-bridge run");
            } else {
                add("Last run", CheckLevel::Ok, format!("{age}s ago"), "");
            }
        } else {
            add("Last run", CheckLevel::Warn, "never".into(), "Start the bridge: torbit-bridge run");
        }
    }

    out
}
