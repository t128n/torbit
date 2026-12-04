use serde::Deserialize;
use sha2::{Digest, Sha256};
use std::cmp::Ordering;
use std::collections::HashMap;
use std::ffi::OsStr;
use std::fs;
use std::path::{Path, PathBuf};

use crate::http::Http;
#[cfg(target_os = "windows")]
use crate::install::installed_exe_path;
#[cfg(target_os = "windows")]
use crate::state::logf;

pub const DEFAULT_REPO: &str = "t128n/torbit";

#[derive(Clone, Debug, Default)]
pub struct UpgradeOptions {
    pub check: bool,
    pub version: Option<String>,
    pub repo: Option<String>,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub struct ReleaseInfo {
    pub tag_name: String,
    pub version: String,
    pub asset_name: String,
    pub asset_url: Option<String>,
    pub checksums_url: Option<String>,
    pub html_url: String,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub enum UpdateCheckOutcome {
    UpToDate {
        current: String,
        latest: String,
        tag: String,
    },
    UpdateAvailable {
        current: String,
        release: ReleaseInfo,
    },
    OlderTarget {
        current: String,
        release: ReleaseInfo,
    },
}

#[derive(Clone, Debug, PartialEq, Eq)]
#[cfg_attr(not(target_os = "windows"), allow(dead_code))]
pub enum UpgradeOutcome {
    Checked(UpdateCheckOutcome),
    AlreadyOnVersion {
        version: String,
    },
    Upgraded {
        from: String,
        to: String,
        tag: String,
        updated_paths: Vec<PathBuf>,
    },
}

#[derive(Deserialize)]
struct RawAsset {
    name: String,
    browser_download_url: String,
}

#[derive(Deserialize)]
struct RawRelease {
    tag_name: String,
    #[serde(default)]
    html_url: String,
    #[serde(default)]
    assets: Vec<RawAsset>,
}

pub fn validate_repo(raw: &str) -> Result<String, String> {
    let trimmed = raw.trim();
    let mut parts = trimmed.split('/');
    let owner = parts.next().unwrap_or("");
    let name = parts.next().unwrap_or("");
    if parts.next().is_some() || owner.is_empty() || name.is_empty() {
        return Err(format!("invalid --repo \"{trimmed}\": expected <owner/name>"));
    }
    let valid_seg = |s: &str| {
        s.chars()
            .all(|c| c.is_ascii_alphanumeric() || matches!(c, '-' | '_' | '.'))
            && !s.contains("..")
    };
    if !valid_seg(owner) || !valid_seg(name) {
        return Err(format!("invalid --repo \"{trimmed}\": expected <owner/name>"));
    }
    Ok(format!("{owner}/{name}"))
}

pub fn normalize_version_tag(raw: &str) -> Result<(String, String), String> {
    let trimmed = raw.trim();
    if trimmed.is_empty() {
        return Err("version must not be empty".into());
    }
    let version = trimmed
        .strip_prefix("torbit-v")
        .or_else(|| trimmed.strip_prefix('v'))
        .unwrap_or(trimmed);
    if version.is_empty()
        || version.contains('/')
        || version.contains('\\')
        || version.contains("..")
        || !version
            .chars()
            .all(|c| c.is_ascii_alphanumeric() || matches!(c, '.' | '-' | '+'))
    {
        return Err(format!("invalid version \"{trimmed}\""));
    }
    Ok((version.to_string(), format!("torbit-v{version}")))
}

fn strip_tag_prefix(s: &str) -> &str {
    let s = s.trim();
    s.strip_prefix("torbit-v")
        .or_else(|| s.strip_prefix('v'))
        .unwrap_or(s)
}

pub fn compare_semver(a: &str, b: &str) -> Ordering {
    let split = |s: &str| -> (Vec<u64>, Option<String>) {
        let clean = strip_tag_prefix(s);
        let clean = clean.split('+').next().unwrap_or(clean);
        let (core, pre) = match clean.split_once('-') {
            Some((c, p)) => (c, Some(p.to_string())),
            None => (clean, None),
        };
        let nums = core
            .split('.')
            .map(|p| p.parse::<u64>().unwrap_or(0))
            .collect();
        (nums, pre)
    };
    let (va, pa) = split(a);
    let (vb, pb) = split(b);
    let len = va.len().max(vb.len());
    for i in 0..len {
        let x = va.get(i).copied().unwrap_or(0);
        let y = vb.get(i).copied().unwrap_or(0);
        match x.cmp(&y) {
            Ordering::Equal => continue,
            ord => return ord,
        }
    }
    match (pa, pb) {
        (None, None) => Ordering::Equal,
        (None, Some(_)) => Ordering::Greater,
        (Some(_), None) => Ordering::Less,
        (Some(a), Some(b)) => a.cmp(&b),
    }
}

pub fn release_api_url(repo: &str, version: Option<&str>) -> Result<String, String> {
    let repo = validate_repo(repo)?;
    match version {
        Some(v) => {
            let (_, tag) = normalize_version_tag(v)?;
            Ok(format!("https://api.github.com/repos/{repo}/releases/tags/{tag}"))
        }
        None => Ok(format!("https://api.github.com/repos/{repo}/releases/latest")),
    }
}

pub fn parse_release_json(body: &str) -> Result<ReleaseInfo, String> {
    let raw: RawRelease =
        serde_json::from_str(body).map_err(|e| format!("parse GitHub release JSON: {e}"))?;
    let version = strip_tag_prefix(&raw.tag_name).to_string();
    if version.is_empty() {
        return Err("GitHub release is missing tag_name".into());
    }
    let asset_name = format!("torbit-bridge-windows-x86_64-{version}.exe");
    let asset_url = raw
        .assets
        .iter()
        .find(|a| a.name == asset_name)
        .map(|a| a.browser_download_url.clone());
    let checksums_url = raw
        .assets
        .iter()
        .find(|a| a.name == "SHA256SUMS")
        .map(|a| a.browser_download_url.clone());

    Ok(ReleaseInfo {
        tag_name: raw.tag_name,
        version,
        asset_name,
        asset_url,
        checksums_url,
        html_url: raw.html_url,
    })
}

pub fn parse_sha256sums(content: &str, target_filename: &str) -> Result<String, String> {
    for line in content.lines() {
        let line = line.trim();
        if line.is_empty() || line.starts_with('#') {
            continue;
        }
        let mut parts = line.splitn(2, char::is_whitespace);
        let hash = parts.next().unwrap_or("").trim();
        let rest = parts.next().unwrap_or("").trim();
        if hash.len() != 64 || !hash.chars().all(|c| c.is_ascii_hexdigit()) {
            continue;
        }
        let name = rest.trim_start_matches('*').trim_start_matches("./");
        let matches_exact = name == target_filename;
        let matches_base = Path::new(name).file_name() == Some(OsStr::new(target_filename));
        if matches_exact || matches_base {
            return Ok(hash.to_ascii_lowercase());
        }
    }
    Err(format!("SHA256SUMS does not contain an entry for {target_filename}"))
}

pub fn verify_sha256(bytes: &[u8], expected_hex: &str) -> Result<(), String> {
    let digest = Sha256::digest(bytes);
    let actual = hex::encode(digest);
    let expected = expected_hex.trim().to_ascii_lowercase();
    if actual != expected {
        return Err(format!(
            "SHA-256 mismatch: expected {expected}, got {actual}"
        ));
    }
    Ok(())
}

pub fn replace_exe_at(target: &Path, bytes: &[u8]) -> Result<(), String> {
    if let Some(parent) = target.parent() {
        fs::create_dir_all(parent).map_err(|e| format!("create {}: {e}", parent.display()))?;
    }
    let tmp_path = PathBuf::from(format!("{}.new", target.display()));
    let old_path = PathBuf::from(format!("{}.old", target.display()));

    fs::write(&tmp_path, bytes).map_err(|e| format!("write {}: {e}", tmp_path.display()))?;
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        let _ = fs::set_permissions(&tmp_path, fs::Permissions::from_mode(0o755));
    }

    let had_existing = target.exists();
    if had_existing {
        let _ = fs::remove_file(&old_path);
        fs::rename(target, &old_path).map_err(|e| {
            let _ = fs::remove_file(&tmp_path);
            format!("move existing {} to {}: {e}", target.display(), old_path.display())
        })?;
    }

    if let Err(e) = fs::rename(&tmp_path, target) {
        if had_existing {
            let _ = fs::rename(&old_path, target);
        }
        let _ = fs::remove_file(&tmp_path);
        return Err(format!("install {}: {e}", target.display()));
    }

    let _ = fs::remove_file(&old_path);
    Ok(())
}

pub async fn fetch_release(
    http: &Http,
    repo: Option<&str>,
    version: Option<&str>,
) -> Result<ReleaseInfo, String> {
    let repo = repo.unwrap_or(DEFAULT_REPO);
    let url = release_api_url(repo, version)?;
    let mut headers = HashMap::new();
    headers.insert("Accept".into(), "application/vnd.github+json".into());
    headers.insert("X-GitHub-Api-Version".into(), "2022-11-28".into());

    let reply = http
        .request(reqwest::Method::GET, &url, headers, None, None)
        .await;
    if reply.status == 0 {
        return Err(format!(
            "could not reach GitHub ({})",
            reply.err.unwrap_or_else(|| "network error".into())
        ));
    }
    if reply.status == 404 {
        return Err(match version {
            Some(v) => format!("release {v} not found in {repo}"),
            None => format!("no releases found in {repo}"),
        });
    }
    if reply.status != 200 {
        return Err(format!("GitHub API returned HTTP {}", reply.status));
    }
    parse_release_json(&reply.body)
}

pub async fn check_for_updates(
    http: &Http,
    repo: Option<&str>,
    version: Option<&str>,
) -> Result<UpdateCheckOutcome, String> {
    let release = fetch_release(http, repo, version).await?;
    let current = env!("CARGO_PKG_VERSION").to_string();
    match compare_semver(&release.version, &current) {
        Ordering::Greater => Ok(UpdateCheckOutcome::UpdateAvailable { current, release }),
        Ordering::Equal => Ok(UpdateCheckOutcome::UpToDate {
            current,
            latest: release.version,
            tag: release.tag_name,
        }),
        Ordering::Less => Ok(UpdateCheckOutcome::OlderTarget { current, release }),
    }
}

pub async fn run_upgrade(http: &Http, opts: &UpgradeOptions) -> Result<UpgradeOutcome, String> {
    let check = check_for_updates(http, opts.repo.as_deref(), opts.version.as_deref()).await?;
    if opts.check {
        return Ok(UpgradeOutcome::Checked(check));
    }

    #[cfg(not(target_os = "windows"))]
    {
        let _ = check;
        return Err(
            "self-upgrade is only supported on Windows standalone .exe builds; use --check to inspect releases"
                .into(),
        );
    }

    #[cfg(target_os = "windows")]
    {
        let release = match check {
            UpdateCheckOutcome::UpToDate { current, .. } if opts.version.is_none() => {
                return Ok(UpgradeOutcome::AlreadyOnVersion { version: current });
            }
            UpdateCheckOutcome::UpToDate { current, .. } => {
                return Ok(UpgradeOutcome::AlreadyOnVersion { version: current });
            }
            UpdateCheckOutcome::UpdateAvailable { release, .. }
            | UpdateCheckOutcome::OlderTarget { release, .. } => release,
        };

        let asset_url = release.asset_url.as_deref().ok_or_else(|| {
            format!(
                "release {} does not contain asset {}",
                release.tag_name, release.asset_name
            )
        })?;
        let checksums_url = release.checksums_url.as_deref().ok_or_else(|| {
            format!("release {} does not contain SHA256SUMS", release.tag_name)
        })?;

        let sums_bytes = http.download_bytes(checksums_url).await?;
        let sums_text = String::from_utf8(sums_bytes)
            .map_err(|_| "SHA256SUMS is not valid UTF-8".to_string())?;
        let expected_hash = parse_sha256sums(&sums_text, &release.asset_name)?;

        let exe_bytes = http.download_bytes(asset_url).await?;
        verify_sha256(&exe_bytes, &expected_hash)?;

        let current_exe =
            std::env::current_exe().map_err(|e| format!("locate current exe: {e}"))?;
        replace_exe_at(&current_exe, &exe_bytes)?;
        let mut updated_paths = vec![current_exe.clone()];

        if let Ok(installed) = installed_exe_path() {
            if installed.exists()
                && fs::canonicalize(&installed).ok() != fs::canonicalize(&current_exe).ok()
            {
                replace_exe_at(&installed, &exe_bytes)?;
                updated_paths.push(installed);
            }
        }

        let from = env!("CARGO_PKG_VERSION").to_string();
        logf(&format!(
            "upgraded torbit-bridge from {} to {} ({})",
            from, release.version, release.tag_name
        ));

        Ok(UpgradeOutcome::Upgraded {
            from,
            to: release.version,
            tag: release.tag_name,
            updated_paths,
        })
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::time::{SystemTime, UNIX_EPOCH};

    #[test]
    fn compare_semver_orders_versions_and_prereleases() {
        assert_eq!(compare_semver("0.5.2", "0.5.1"), Ordering::Greater);
        assert_eq!(compare_semver("0.5.10", "0.5.2"), Ordering::Greater);
        assert_eq!(compare_semver("torbit-v0.5.1", "0.5.1"), Ordering::Equal);
        assert_eq!(compare_semver("v0.5.1", "0.5.2"), Ordering::Less);
        assert_eq!(compare_semver("0.5.2-rc.1", "0.5.2"), Ordering::Less);
        assert_eq!(compare_semver("0.5.2-rc.2", "0.5.2-rc.1"), Ordering::Greater);
    }

    #[test]
    fn normalize_version_tag_accepts_common_formats_and_rejects_bad_input() {
        assert_eq!(
            normalize_version_tag("0.5.2").unwrap(),
            ("0.5.2".into(), "torbit-v0.5.2".into())
        );
        assert_eq!(
            normalize_version_tag("v0.5.2").unwrap(),
            ("0.5.2".into(), "torbit-v0.5.2".into())
        );
        assert_eq!(
            normalize_version_tag("torbit-v0.5.2").unwrap(),
            ("0.5.2".into(), "torbit-v0.5.2".into())
        );
        assert!(normalize_version_tag("").is_err());
        assert!(normalize_version_tag("../0.5.2").is_err());
        assert!(normalize_version_tag("0.5.2/bad").is_err());
    }

    #[test]
    fn validate_repo_checks_owner_name_format() {
        assert_eq!(validate_repo("t128n/torbit").unwrap(), "t128n/torbit");
        assert_eq!(validate_repo(" t128n/torbit ").unwrap(), "t128n/torbit");
        assert!(validate_repo("torbit").is_err());
        assert!(validate_repo("a/b/c").is_err());
        assert!(validate_repo("/torbit").is_err());
        assert!(validate_repo("t128n/").is_err());
    }

    #[test]
    fn release_api_url_builds_latest_and_tag_urls() {
        assert_eq!(
            release_api_url("t128n/torbit", None).unwrap(),
            "https://api.github.com/repos/t128n/torbit/releases/latest"
        );
        assert_eq!(
            release_api_url("t128n/torbit", Some("0.5.2")).unwrap(),
            "https://api.github.com/repos/t128n/torbit/releases/tags/torbit-v0.5.2"
        );
    }

    #[test]
    fn parse_release_json_extracts_windows_asset_and_checksums() {
        let json = r#"{
            "tag_name": "torbit-v0.5.2",
            "html_url": "https://github.com/t128n/torbit/releases/tag/torbit-v0.5.2",
            "assets": [
                {
                    "name": "torbit-bridge-windows-x86_64-0.5.2.exe",
                    "browser_download_url": "https://github.com/t128n/torbit/releases/download/torbit-v0.5.2/torbit-bridge-windows-x86_64-0.5.2.exe"
                },
                {
                    "name": "SHA256SUMS",
                    "browser_download_url": "https://github.com/t128n/torbit/releases/download/torbit-v0.5.2/SHA256SUMS"
                }
            ]
        }"#;
        let info = parse_release_json(json).unwrap();
        assert_eq!(info.version, "0.5.2");
        assert_eq!(info.tag_name, "torbit-v0.5.2");
        assert_eq!(info.asset_name, "torbit-bridge-windows-x86_64-0.5.2.exe");
        assert!(info.asset_url.is_some());
        assert!(info.checksums_url.is_some());
    }

    #[test]
    fn parse_sha256sums_handles_standard_and_binary_formats() {
        let hash = "a".repeat(64);
        let upper = "B".repeat(64);
        let sums = format!(
            "# comment\n{hash}  torbit-bridge-windows-x86_64-0.5.2.exe\n{upper} *./other-file.zip\n"
        );
        assert_eq!(
            parse_sha256sums(&sums, "torbit-bridge-windows-x86_64-0.5.2.exe").unwrap(),
            hash
        );
        assert_eq!(
            parse_sha256sums(&sums, "other-file.zip").unwrap(),
            "b".repeat(64)
        );
        assert!(parse_sha256sums(&sums, "missing.exe").is_err());
    }

    #[test]
    fn verify_sha256_accepts_match_and_rejects_mismatch() {
        let payload = b"torbit-bridge-test";
        let expected = hex::encode(Sha256::digest(payload));
        assert!(verify_sha256(payload, &expected.to_uppercase()).is_ok());
        assert!(verify_sha256(b"tampered", &expected).is_err());
    }

    #[test]
    fn replace_exe_at_replaces_existing_file_cleanly() {
        let uniq = SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .unwrap()
            .as_nanos();
        let dir = std::env::temp_dir().join(format!("torbit-upgrade-test-{uniq}"));
        fs::create_dir_all(&dir).unwrap();
        let target = dir.join("torbit-bridge.exe");
        fs::write(&target, b"old-binary").unwrap();

        replace_exe_at(&target, b"new-binary").unwrap();
        assert_eq!(fs::read(&target).unwrap(), b"new-binary");
        assert!(!dir.join("torbit-bridge.exe.new").exists());
        assert!(!dir.join("torbit-bridge.exe.old").exists());

        let _ = fs::remove_dir_all(&dir);
    }
}
