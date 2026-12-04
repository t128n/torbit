use chrono::{DateTime, Duration as ChronoDuration, Utc};
use std::time::Duration;
use tokio::time::sleep;

use crate::http::{Http, Outcome, send_item};
use crate::mcp::McpOutlookAdapter;
use crate::mime::ItemRef;
use crate::sign::{FileKeyStore, P256Signer};
use crate::state::{Config, ItemRecord, OutcomeKind, fmt_time, logf, parse_time, read_config, read_state, update_state};

const RETRY_DELAYS_SECS: [u64; 3] = [5, 15, 45];
const CURSOR_OVERLAP_MINS: i64 = 10;
const MAX_ATTEMPTS: usize = 4;

#[derive(Clone, Debug, Default)]
pub struct SweepResult {
    pub seen: usize,
    pub delivered: usize,
    pub skipped: usize,
    pub pending: usize,
}

pub struct Engine {
    http: Http,
    cfg: Config,
    signer: P256Signer,
    adapter: McpOutlookAdapter,
}

impl Engine {
    pub fn new(http: Http, cfg: Config, signer: P256Signer, adapter: McpOutlookAdapter) -> Self {
        Self {
            http,
            cfg,
            signer,
            adapter,
        }
    }

    pub async fn sweep(&mut self, since: DateTime<Utc>, track_pending: bool) -> Result<SweepResult, String> {
        let mut known = read_state()?.items;
        let items: Vec<ItemRef> = self
            .adapter
            .list(since)
            .await
            .map_err(|e| e.message)?
            .into_iter()
            .filter(|it| it.received_time >= since)
            .collect();

        let mut res = SweepResult {
            seen: items.len(),
            ..Default::default()
        };
        let mut unresolved: Vec<ItemRef> = Vec::new();
        let mut halted = false;

        for it in &items {
            if known.contains_key(&it.entry_id) {
                continue;
            }
            if halted {
                unresolved.push(it.clone());
                continue;
            }

            let mut last_res = None;
            for attempt in 1..=MAX_ATTEMPTS {
                let r = send_item(&self.http, &self.cfg, &self.signer, it, &mut self.adapter).await?;
                let retry = r.outcome == Outcome::Retry;
                last_res = Some(r);
                if !retry || attempt >= MAX_ATTEMPTS {
                    break;
                }
                let delay = RETRY_DELAYS_SECS[(attempt - 1).min(RETRY_DELAYS_SECS.len() - 1)];
                sleep(Duration::from_secs(delay)).await;
            }

            let r = last_res.unwrap();
            if r.outcome == Outcome::Retry {
                halted = true;
                unresolved.push(it.clone());
                continue;
            }

            let rec = match r.outcome {
                Outcome::Delivered => {
                    res.delivered += 1;
                    ItemRecord {
                        outcome: OutcomeKind::Delivered,
                        status: r.status,
                        at: fmt_time(Utc::now()),
                        received: None,
                    }
                }
                Outcome::Permanent | Outcome::Retry => {
                    res.skipped += 1;
                    ItemRecord {
                        outcome: OutcomeKind::Skipped,
                        status: r.status,
                        at: fmt_time(Utc::now()),
                        received: Some(fmt_time(it.received_time)),
                    }
                }
            };
            update_state(|st| {
                st.items.insert(it.entry_id.clone(), rec.clone());
            })?;
            known.insert(it.entry_id.clone(), rec);
        }

        res.pending = unresolved.len();
        if track_pending {
            let cursor = if !unresolved.is_empty() {
                unresolved.iter().map(|u| u.received_time).min()
            } else {
                items.iter().map(|i| i.received_time).max()
            };
            let now = fmt_time(Utc::now());
            let pending_ids: Vec<String> = unresolved.into_iter().map(|u| u.entry_id).collect();
            update_state(|st| {
                st.pending = pending_ids;
                st.last_run = Some(now.clone());
                st.last_sweep = Some(now);
                if let Some(c) = cursor {
                    st.cursor = Some(fmt_time(c));
                }
            })?;
        }

        logf(&format!(
            "sweep: seen {}, delivered {}, skipped {}, pending {}",
            res.seen, res.delivered, res.skipped, res.pending
        ));
        Ok(res)
    }

    pub async fn run_once(&mut self) -> Result<SweepResult, String> {
        let st = read_state()?;
        let since = if let Some(cursor) = parse_time(st.cursor.as_deref()) {
            cursor - ChronoDuration::minutes(CURSOR_OVERLAP_MINS)
        } else {
            parse_time(Some(&self.cfg.enrolled_at))
                .unwrap_or_else(|| Utc::now() - ChronoDuration::hours(1))
        };
        self.sweep(since, true).await
    }

    pub async fn backfill(&mut self, since: DateTime<Utc>) -> Result<SweepResult, String> {
        self.sweep(since, false).await
    }

    pub async fn close(self) {
        self.adapter.close().await;
    }
}

#[derive(Clone, Debug, Default)]
pub struct BridgeStatus {
    pub enrolled: bool,
    pub device_id: String,
    pub server: String,
    pub address: String,
    pub key_provider: String,
    pub key_present: bool,
    pub last_run: String,
    pub delivered: usize,
    pub skipped: usize,
    pub pending: usize,
}

pub fn get_status() -> BridgeStatus {
    let Ok(Some(cfg)) = read_config() else {
        return BridgeStatus::default();
    };
    let st = read_state().unwrap_or_default();
    let key_present = FileKeyStore::open_default()
        .and_then(|ks| ks.public_key(&cfg.key_name))
        .is_ok();
    let delivered = st
        .items
        .values()
        .filter(|r| r.outcome == OutcomeKind::Delivered)
        .count();
    let skipped = st
        .items
        .values()
        .filter(|r| r.outcome == OutcomeKind::Skipped)
        .count();
    BridgeStatus {
        enrolled: true,
        device_id: cfg.device_id,
        server: cfg.server,
        address: cfg.address,
        key_provider: cfg.key_provider,
        key_present,
        last_run: st.last_run.unwrap_or_else(|| "never".into()),
        delivered,
        skipped,
        pending: st.pending.len(),
    }
}
