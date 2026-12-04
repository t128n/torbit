use chrono::{DateTime, Utc};
use serde::{Deserialize, Serialize};
use std::collections::HashMap;
use std::env;
use std::fs::{self, OpenOptions};
use std::io::Write;
use std::path::PathBuf;

pub const NOT_ENROLLED: &str = "this computer is not enrolled; run: torbit-bridge setup";

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct Config {
    pub server: String,
    pub workspace_id: String,
    pub device_id: String,
    pub address: String,
    pub device_name: String,
    pub key_name: String,
    pub key_provider: String,
    pub enrolled_at: String,
}

#[derive(Clone, Debug, Serialize, Deserialize, PartialEq, Eq)]
#[serde(rename_all = "lowercase")]
pub enum OutcomeKind {
    Delivered,
    Skipped,
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct ItemRecord {
    pub outcome: OutcomeKind,
    pub status: u16,
    pub at: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub received: Option<String>,
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct State {
    #[serde(default = "default_version")]
    pub version: u32,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub cursor: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub last_run: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub last_sweep: Option<String>,
    #[serde(default)]
    pub items: HashMap<String, ItemRecord>,
    #[serde(default)]
    pub pending: Vec<String>,
}

fn default_version() -> u32 {
    1
}

impl Default for State {
    fn default() -> Self {
        Self {
            version: 1,
            cursor: None,
            last_run: None,
            last_sweep: None,
            items: HashMap::new(),
            pending: Vec::new(),
        }
    }
}

fn override_home() -> Option<PathBuf> {
    env::var("TORBIT_BRIDGE_HOME")
        .ok()
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty())
        .map(PathBuf::from)
}

pub fn config_dir() -> Result<PathBuf, String> {
    let dir = if let Some(p) = override_home() {
        p
    } else {
        #[cfg(target_os = "windows")]
        let base = env::var("LOCALAPPDATA")
            .or_else(|_| env::var("APPDATA"))
            .map(|p| PathBuf::from(p).join("Torbit").join("Bridge"));
        #[cfg(not(target_os = "windows"))]
        let base = env::var("XDG_CONFIG_HOME")
            .ok()
            .filter(|s| !s.trim().is_empty())
            .map(PathBuf::from)
            .or_else(|| env::var("HOME").ok().map(|h| PathBuf::from(h).join(".config")))
            .map(|p| p.join("torbit-bridge"))
            .ok_or_else(|| "cannot determine config directory; set TORBIT_BRIDGE_HOME".to_string());
        base.map_err(|e| e.to_string())?
    };
    fs::create_dir_all(&dir).map_err(|e| format!("create {}: {e}", dir.display()))?;
    Ok(dir)
}

pub fn data_dir() -> Result<PathBuf, String> {
    let dir = if let Some(p) = override_home() {
        p
    } else {
        #[cfg(target_os = "windows")]
        let base = env::var("LOCALAPPDATA")
            .or_else(|_| env::var("APPDATA"))
            .map(|p| PathBuf::from(p).join("Torbit").join("Bridge"));
        #[cfg(not(target_os = "windows"))]
        let base = env::var("XDG_DATA_HOME")
            .ok()
            .filter(|s| !s.trim().is_empty())
            .map(PathBuf::from)
            .or_else(|| env::var("HOME").ok().map(|h| PathBuf::from(h).join(".local").join("share")))
            .map(|p| p.join("torbit-bridge"))
            .ok_or_else(|| "cannot determine data directory; set TORBIT_BRIDGE_HOME".to_string());
        base.map_err(|e| e.to_string())?
    };
    fs::create_dir_all(&dir).map_err(|e| format!("create {}: {e}", dir.display()))?;
    Ok(dir)
}

pub fn fmt_time(dt: DateTime<Utc>) -> String {
    dt.format("%Y-%m-%dT%H:%M:%SZ").to_string()
}

pub fn parse_time(s: Option<&str>) -> Option<DateTime<Utc>> {
    let raw = s?.trim();
    if raw.is_empty() {
        return None;
    }
    DateTime::parse_from_rfc3339(raw)
        .ok()
        .map(|dt| dt.with_timezone(&Utc))
}

pub fn read_config() -> Result<Option<Config>, String> {
    let path = config_dir()?.join("config.json");
    if !path.exists() {
        return Ok(None);
    }
    let raw = fs::read_to_string(&path).map_err(|e| format!("read {}: {e}", path.display()))?;
    let cfg: Config = serde_json::from_str(&raw).map_err(|e| format!("parse {}: {e}", path.display()))?;
    Ok(Some(cfg))
}

pub fn write_config(cfg: &Config) -> Result<(), String> {
    let path = config_dir()?.join("config.json");
    let data = serde_json::to_string_pretty(cfg).map_err(|e| format!("serialize config: {e}"))?;
    fs::write(&path, data).map_err(|e| format!("write {}: {e}", path.display()))?;
    Ok(())
}

pub fn read_state() -> Result<State, String> {
    let path = data_dir()?.join("state.json");
    if !path.exists() {
        return Ok(State::default());
    }
    let raw = fs::read_to_string(&path).map_err(|e| format!("read {}: {e}", path.display()))?;
    let st: State = serde_json::from_str(&raw).map_err(|e| format!("parse {}: {e}", path.display()))?;
    Ok(st)
}

pub fn write_state(st: &State) -> Result<(), String> {
    let path = data_dir()?.join("state.json");
    let data = serde_json::to_string_pretty(st).map_err(|e| format!("serialize state: {e}"))?;
    fs::write(&path, data).map_err(|e| format!("write {}: {e}", path.display()))?;
    Ok(())
}

pub fn update_state(mutate: impl FnOnce(&mut State)) -> Result<(), String> {
    let mut st = read_state()?;
    mutate(&mut st);
    write_state(&st)
}

pub fn logf(msg: &str) {
    let Ok(dir) = data_dir() else { return };
    let path = dir.join("bridge.log");
    let line = format!("{}  {}\n", fmt_time(Utc::now()), msg);
    if let Ok(mut f) = OpenOptions::new().create(true).append(true).open(&path) {
        let _ = f.write_all(line.as_bytes());
    }
}

pub fn read_recent_logs(limit: usize) -> Vec<String> {
    let Ok(dir) = data_dir() else { return Vec::new() };
    let Ok(raw) = fs::read_to_string(dir.join("bridge.log")) else {
        return Vec::new();
    };
    let lines: Vec<String> = raw.lines().map(|l| l.to_string()).collect();
    let start = lines.len().saturating_sub(limit);
    lines[start..].to_vec()
}
