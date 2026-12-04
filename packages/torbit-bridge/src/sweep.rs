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
                let delay = retry_delay_secs(attempt);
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
            let cursor = next_cursor_for(&unresolved, &items);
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
        let since = compute_since(st.cursor.as_deref(), &self.cfg.enrolled_at, Utc::now());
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

fn retry_delay_secs(attempt: usize) -> u64 {
    let idx = attempt.saturating_sub(1).min(RETRY_DELAYS_SECS.len() - 1);
    RETRY_DELAYS_SECS[idx]
}

fn compute_since(cursor: Option<&str>, enrolled_at: &str, now: DateTime<Utc>) -> DateTime<Utc> {
    if let Some(c) = parse_time(cursor) {
        c - ChronoDuration::minutes(CURSOR_OVERLAP_MINS)
    } else {
        parse_time(Some(enrolled_at)).unwrap_or_else(|| now - ChronoDuration::hours(1))
    }
}

fn next_cursor_for(unresolved: &[ItemRef], items: &[ItemRef]) -> Option<DateTime<Utc>> {
    if !unresolved.is_empty() {
        unresolved.iter().map(|u| u.received_time).min()
    } else {
        items.iter().map(|i| i.received_time).max()
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn compute_since_applies_overlap_or_falls_back() {
        let now = parse_time(Some("2026-12-04T12:00:00Z")).unwrap();
        let with_cursor = compute_since(Some("2026-12-04T11:30:00Z"), "2026-12-01T00:00:00Z", now);
        assert_eq!(fmt_time(with_cursor), "2026-12-04T11:20:00Z");

        let from_enrolled = compute_since(None, "2026-12-04T08:00:00Z", now);
        assert_eq!(fmt_time(from_enrolled), "2026-12-04T08:00:00Z");

        let fallback = compute_since(Some("bad"), "bad", now);
        assert_eq!(fmt_time(fallback), "2026-12-04T11:00:00Z");
    }

    #[test]
    fn retry_delay_secs_clamps_to_schedule() {
        assert_eq!(retry_delay_secs(1), 5);
        assert_eq!(retry_delay_secs(2), 15);
        assert_eq!(retry_delay_secs(3), 45);
        assert_eq!(retry_delay_secs(4), 45);
    }

    #[test]
    fn next_cursor_for_picks_min_unresolved_or_max_items() {
        let t1 = parse_time(Some("2026-12-04T10:00:00Z")).unwrap();
        let t2 = parse_time(Some("2026-12-04T10:05:00Z")).unwrap();
        let t3 = parse_time(Some("2026-12-04T10:10:00Z")).unwrap();
        let items = vec![
            ItemRef { entry_id: "1".into(), received_time: t1, size: 10 },
            ItemRef { entry_id: "2".into(), received_time: t2, size: 10 },
            ItemRef { entry_id: "3".into(), received_time: t3, size: 10 },
        ];
        assert_eq!(next_cursor_for(&[], &items), Some(t3));

        let unresolved = vec![items[2].clone(), items[1].clone()];
        assert_eq!(next_cursor_for(&unresolved, &items), Some(t2));
        assert_eq!(next_cursor_for(&[], &[]), None);
    }
}
