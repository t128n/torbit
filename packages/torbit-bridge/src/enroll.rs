use chrono::Utc;
use serde::Deserialize;
use serde_json::json;
use std::collections::HashMap;
use std::env;
use std::fs;
use url::Url;

use crate::http::{Http, assert_server_url};
use crate::sign::FileKeyStore;
use crate::state::{Config, OutcomeKind, config_dir, data_dir, fmt_time, logf, parse_time, read_config, update_state, write_config};

#[derive(Clone, Debug)]
pub enum Credential {
    Session(String),
    Api(String),
}

impl Credential {
    pub fn headers(&self, server: &str) -> HashMap<String, String> {
        let mut h = HashMap::new();
        if let Ok(u) = Url::parse(server) {
            if let Some(host) = u.host_str() {
                let port = u.port().map(|p| format!(":{p}")).unwrap_or_default();
                h.insert("Origin".into(), format!("{}://{}{}", u.scheme(), host, port));
            }
        }
        h.insert("Accept".into(), "application/json".into());
        match self {
            Credential::Api(v) => {
                h.insert("Authorization".into(), format!("Bearer {v}"));
            }
            Credential::Session(v) => {
                h.insert("Cookie".into(), format!("__Host-orbit_session={v}"));
            }
        }
        h
    }
}

#[derive(Deserialize)]
struct EnrollResponse {
    id: Option<String>,
    address: Option<String>,
    name: Option<String>,
}

pub async fn enroll(
    http: &Http,
    keys: &FileKeyStore,
    server: &str,
    workspace_id: &str,
    name: Option<&str>,
    cred: &Credential,
    force: bool,
) -> Result<Config, String> {
    assert_server_url(server)?;
    let default_name = env::var("COMPUTERNAME")
        .or_else(|_| env::var("HOSTNAME"))
        .unwrap_or_else(|_| "Outlook bridge".into());
    let mut dev_name = name.filter(|s| !s.is_empty()).unwrap_or(&default_name).to_string();
    if dev_name.chars().count() > 80 {
        dev_name = dev_name.chars().take(80).collect();
    }

    if read_config()?.is_some() && !force {
        return Err("this computer is already enrolled; use --force to enroll again".into());
    }

    let key_name = format!("Torbit-Bridge-{}", uuid::Uuid::new_v4().simple());
    let created = keys.create(&key_name)?;

    let server_clean = server.trim_end_matches('/');
    let url = enroll_url(server_clean, workspace_id);
    let body = enroll_payload(&dev_name, &created.spki_base64);

    let res = http
        .request(
            reqwest::Method::POST,
            &url,
            cred.headers(server_clean),
            Some("application/json"),
            Some(body),
        )
        .await;

    if res.status != 201 {
        let _ = keys.delete(&key_name);
        return match res.status {
            401 | 403 => Err("Orbit did not accept the credential. Sign in again and use a fresh session token".into()),
            404 => Err("Orbit answered 404. Check the workspace id and that the bridge is turned on for this server".into()),
            0 => Err(format!("could not reach Orbit ({})", res.err.unwrap_or_default())),
            s => Err(format!("enrollment failed with status {s}")),
        };
    }

    let dev = match parse_enroll_response(&res.body) {
        Ok(d) => d,
        Err(e) => {
            let _ = keys.delete(&key_name);
            return Err(e);
        }
    };
    let device_id = dev.id.unwrap();

    let cfg = Config {
        server: server_clean.to_string(),
        workspace_id: workspace_id.to_string(),
        device_id,
        address: dev.address.unwrap_or_default(),
        device_name: dev.name.unwrap_or(dev_name),
        key_name: key_name.clone(),
        key_provider: created.provider,
        enrolled_at: fmt_time(Utc::now()),
    };

    if let Err(e) = write_config(&cfg) {
        let _ = keys.delete(&key_name);
        return Err(e);
    }

    if force {
        let _ = update_state(|st| {
            let mut oldest = None;
            st.items.retain(|_, rec| {
                let drop_it = rec.outcome == OutcomeKind::Skipped && (rec.status == 401 || rec.status == 404);
                if drop_it {
                    if let Some(t) = parse_time(rec.received.as_deref()) {
                        if oldest.is_none_or(|o| t < o) {
                            oldest = Some(t);
                        }
                    }
                }
                !drop_it
            });
            if let (Some(c), Some(o)) = (parse_time(st.cursor.as_deref()), oldest) {
                if c > o {
                    st.cursor = Some(fmt_time(o));
                }
            }
        });
    }

    logf(&format!("enrolled device {} ({})", cfg.device_id, cfg.key_provider));
    Ok(cfg)
}

pub async fn revoke(
    http: &Http,
    keys: &FileKeyStore,
    cred: Option<&Credential>,
    local_only: bool,
) -> Result<(), String> {
    let cfg = read_config()?.ok_or_else(|| "this computer is not enrolled".to_string())?;
    if !local_only {
        let cred = cred.ok_or_else(|| "a credential is needed to revoke in Orbit; or use --local-only".to_string())?;
        assert_server_url(&cfg.server)?;
        let url = format!(
            "{}/api/v1/workspaces/{}/mail/bridge/devices/{}",
            cfg.server.trim_end_matches('/'),
            cfg.workspace_id,
            cfg.device_id
        );
        let res = http
            .request(reqwest::Method::DELETE, &url, cred.headers(&cfg.server), None, None)
            .await;
        match res.status {
            200 | 204 => {}
            401 | 403 => return Err("Orbit did not accept the credential.".into()),
            404 => return Err("Orbit does not know this device; use --local-only to remove local data.".into()),
            0 => return Err(format!("could not reach Orbit ({})", res.err.unwrap_or_default())),
            s => return Err(format!("revoke failed with status {s}")),
        }
    }
    let _ = keys.delete(&cfg.key_name);
    if let Ok(dir) = config_dir() {
        let _ = fs::remove_file(dir.join("config.json"));
    }
    if let Ok(dir) = data_dir() {
        let _ = fs::remove_file(dir.join("state.json"));
    }
    logf(&format!("revoked device {}; local key, config and state removed", cfg.device_id));
    Ok(())
}

fn enroll_url(server_clean: &str, workspace_id: &str) -> String {
    format!("{server_clean}/api/v1/workspaces/{workspace_id}/mail/bridge/devices")
}

fn enroll_payload(dev_name: &str, spki_base64: &str) -> Vec<u8> {
    serde_json::to_vec(&json!({
        "name": dev_name,
        "public_key": spki_base64
    }))
    .unwrap()
}

fn parse_enroll_response(body: &str) -> Result<EnrollResponse, String> {
    let mut dev: EnrollResponse = serde_json::from_str(body)
        .map_err(|_| "Orbit answered with an unexpected enrollment response".to_string())?;
    let id = dev
        .id
        .take()
        .filter(|s| !s.is_empty())
        .ok_or_else(|| "Orbit answered with an unexpected enrollment response".to_string())?;
    dev.id = Some(id);
    Ok(dev)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn credential_headers_set_origin_accept_and_auth() {
        let api = Credential::Api("orb_secret".into());
        let h = api.headers("https://orbit.example.com:8443/path");
        assert_eq!(h.get("Origin").map(String::as_str), Some("https://orbit.example.com:8443"));
        assert_eq!(h.get("Accept").map(String::as_str), Some("application/json"));
        assert_eq!(h.get("Authorization").map(String::as_str), Some("Bearer orb_secret"));
        assert!(!h.contains_key("Cookie"));

        let sess = Credential::Session("sess-123".into());
        let h2 = sess.headers("http://localhost:3000");
        assert_eq!(h2.get("Origin").map(String::as_str), Some("http://localhost:3000"));
        assert_eq!(h2.get("Cookie").map(String::as_str), Some("__Host-orbit_session=sess-123"));
        assert!(!h2.contains_key("Authorization"));
    }

    #[test]
    fn enroll_url_and_payload_format_expected_values() {
        assert_eq!(
            enroll_url("https://orbit.example.com", "ws-42"),
            "https://orbit.example.com/api/v1/workspaces/ws-42/mail/bridge/devices"
        );
        let payload: serde_json::Value =
            serde_json::from_slice(&enroll_payload("Work PC", "BASE64KEY")).unwrap();
        assert_eq!(payload["name"], "Work PC");
        assert_eq!(payload["public_key"], "BASE64KEY");
    }

    #[test]
    fn parse_enroll_response_validates_id_and_extracts_fields() {
        let ok = parse_enroll_response(
            r#"{"id":"dev-1","address":"inbox@orbit.example.com","name":"Laptop"}"#,
        )
        .unwrap();
        assert_eq!(ok.id.as_deref(), Some("dev-1"));
        assert_eq!(ok.address.as_deref(), Some("inbox@orbit.example.com"));
        assert_eq!(ok.name.as_deref(), Some("Laptop"));

        assert!(parse_enroll_response(r#"{"id":"","address":"a@b"}"#).is_err());
        assert!(parse_enroll_response(r#"{"address":"a@b"}"#).is_err());
        assert!(parse_enroll_response("not json").is_err());
    }
}
