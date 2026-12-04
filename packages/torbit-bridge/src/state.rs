use chrono::{DateTime, Utc};
use serde::{Deserialize, Serialize};
use std::collections::HashMap;
use std::env;
use std::fs::{self, OpenOptions};
use std::io::Write;
use std::path::{Path, PathBuf};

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
    read_config_from(&config_dir()?)
}

pub(crate) fn read_config_from(dir: &Path) -> Result<Option<Config>, String> {
    let path = dir.join("config.json");
    if !path.exists() {
        return Ok(None);
    }
    let raw = fs::read_to_string(&path).map_err(|e| format!("read {}: {e}", path.display()))?;
    let cfg: Config = serde_json::from_str(&raw).map_err(|e| format!("parse {}: {e}", path.display()))?;
    Ok(Some(cfg))
}

pub fn write_config(cfg: &Config) -> Result<(), String> {
    write_config_to(&config_dir()?, cfg)
}

pub(crate) fn write_config_to(dir: &Path, cfg: &Config) -> Result<(), String> {
    fs::create_dir_all(dir).map_err(|e| format!("create {}: {e}", dir.display()))?;
    let path = dir.join("config.json");
    let data = serde_json::to_string_pretty(cfg).map_err(|e| format!("serialize config: {e}"))?;
    fs::write(&path, data).map_err(|e| format!("write {}: {e}", path.display()))?;
    Ok(())
}

pub fn read_state() -> Result<State, String> {
    read_state_from(&data_dir()?)
}

pub(crate) fn read_state_from(dir: &Path) -> Result<State, String> {
    let path = dir.join("state.json");
    if !path.exists() {
        return Ok(State::default());
    }
    let raw = fs::read_to_string(&path).map_err(|e| format!("read {}: {e}", path.display()))?;
    let st: State = serde_json::from_str(&raw).map_err(|e| format!("parse {}: {e}", path.display()))?;
    Ok(st)
}

#[allow(dead_code)]
pub fn write_state(st: &State) -> Result<(), String> {
    write_state_to(&data_dir()?, st)
}

pub(crate) fn write_state_to(dir: &Path, st: &State) -> Result<(), String> {
    fs::create_dir_all(dir).map_err(|e| format!("create {}: {e}", dir.display()))?;
    let path = dir.join("state.json");
    let data = serde_json::to_string_pretty(st).map_err(|e| format!("serialize state: {e}"))?;
    fs::write(&path, data).map_err(|e| format!("write {}: {e}", path.display()))?;
    Ok(())
}

pub fn update_state(mutate: impl FnOnce(&mut State)) -> Result<(), String> {
    update_state_in(&data_dir()?, mutate)
}

pub(crate) fn update_state_in(dir: &Path, mutate: impl FnOnce(&mut State)) -> Result<(), String> {
    let mut st = read_state_from(dir)?;
    mutate(&mut st);
    write_state_to(dir, &st)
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

#[cfg(test)]
mod tests {
    use super::*;
    use std::time::{SystemTime, UNIX_EPOCH};

    fn temp_test_dir(label: &str) -> PathBuf {
        let uniq = SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .unwrap()
            .as_nanos();
        let dir = env::temp_dir().join(format!("torbit-state-{label}-{uniq}"));
        fs::create_dir_all(&dir).unwrap();
        dir
    }

    #[test]
    fn fmt_and_parse_time_round_trip() {
        let dt = parse_time(Some("2026-12-04T14:30:00Z")).unwrap();
        assert_eq!(fmt_time(dt), "2026-12-04T14:30:00Z");
        assert!(parse_time(None).is_none());
        assert!(parse_time(Some("   ")).is_none());
        assert!(parse_time(Some("not-a-timestamp")).is_none());
    }

    #[test]
    fn config_round_trip_in_temp_dir() {
        let dir = temp_test_dir("cfg");
        assert!(read_config_from(&dir).unwrap().is_none());

        let cfg = Config {
            server: "https://orbit.example.com".into(),
            workspace_id: "ws-1".into(),
            device_id: "dev-1".into(),
            address: "inbox@orbit.example.com".into(),
            device_name: "Laptop".into(),
            key_name: "Torbit-Bridge-123".into(),
            key_provider: "file-p256".into(),
            enrolled_at: "2026-12-04T14:00:00Z".into(),
        };
        write_config_to(&dir, &cfg).unwrap();
        let loaded = read_config_from(&dir).unwrap().unwrap();
        assert_eq!(loaded.device_id, "dev-1");
        assert_eq!(loaded.server, "https://orbit.example.com");
        assert_eq!(loaded.address, "inbox@orbit.example.com");

        let _ = fs::remove_dir_all(&dir);
    }

    #[test]
    fn state_round_trip_and_update_in_temp_dir() {
        let dir = temp_test_dir("state");
        let empty = read_state_from(&dir).unwrap();
        assert_eq!(empty.version, 1);
        assert!(empty.items.is_empty());

        update_state_in(&dir, |st| {
            st.cursor = Some("2026-12-04T14:15:00Z".into());
            st.last_run = Some("2026-12-04T14:20:00Z".into());
            st.pending = vec!["entry-2".into()];
            st.items.insert(
                "entry-1".into(),
                ItemRecord {
                    outcome: OutcomeKind::Delivered,
                    status: 200,
                    at: "2026-12-04T14:15:00Z".into(),
                    received: None,
                },
            );
        })
        .unwrap();

        let loaded = read_state_from(&dir).unwrap();
        assert_eq!(loaded.cursor.as_deref(), Some("2026-12-04T14:15:00Z"));
        assert_eq!(loaded.pending, vec!["entry-2".to_string()]);
        assert_eq!(loaded.items["entry-1"].outcome, OutcomeKind::Delivered);
        assert_eq!(loaded.items["entry-1"].status, 200);

        let _ = fs::remove_dir_all(&dir);
    }
}
