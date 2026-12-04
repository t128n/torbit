use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Mutex};
use std::thread;
use std::time::Duration;

use rune::{
    App, AppHandle, AppSpec, Cx, El, LoginItemStatus, TextEdit, Tray, TrayEvent, TrayIcon,
    TrayItem, TraySpec, col, el, row, spacer, text,
};
use rune_kit::{
    Badge, BadgeVariant, Button, ButtonVariant, Card, ControlSize, Divider, Field, Kit,
    SegmentedControl, Switch, TextInput,
};

use crate::doctor::{CheckLevel, DoctorCheck, diagnose};
use crate::enroll::{Credential, enroll, revoke};
use crate::http::Http;
use crate::install::{install_self, is_installed, uninstall_self};
use crate::mcp::{AuthStatus, McpOutlookAdapter, read_mcp_health};
use crate::sign::FileKeyStore;
use crate::state::{read_config, read_recent_logs};
use crate::sweep::{Engine, get_status};
use crate::upgrade::{UpdateCheckOutcome, UpgradeOptions, UpgradeOutcome, check_for_updates, run_upgrade};

#[derive(Clone, Debug)]
pub struct UiSnapshot {
    pub enrolled: bool,
    pub installed: bool,
    pub device_id: String,
    pub server: String,
    pub address: String,
    pub last_run: String,
    pub delivered: usize,
    pub skipped: usize,
    pub pending: usize,
    pub mcp_available: bool,
    pub mcp_version: String,
    pub outlook_auth: AuthStatus,
    pub outlook_detail: String,
    pub checks: Vec<DoctorCheck>,
    pub logs: Vec<String>,
}

impl UiSnapshot {
    pub fn sample_connected() -> Self {
        Self {
            enrolled: true,
            installed: true,
            device_id: "dev-8f3a1c20".into(),
            server: "https://orbit.example.com".into(),
            address: "inbox@orbit.example.com".into(),
            last_run: "2m ago".into(),
            delivered: 142,
            skipped: 0,
            pending: 0,
            mcp_available: true,
            mcp_version: "0.3.1".into(),
            outlook_auth: AuthStatus::Authenticated,
            outlook_detail: "torben@example.com".into(),
            checks: vec![
                DoctorCheck {
                    name: "msoutlook-mcp".into(),
                    level: CheckLevel::Ok,
                    detail: "v0.3.1 (stdio MCP)".into(),
                    hint: String::new(),
                },
                DoctorCheck {
                    name: "Outlook auth".into(),
                    level: CheckLevel::Ok,
                    detail: "Authenticated".into(),
                    hint: String::new(),
                },
                DoctorCheck {
                    name: "Enrollment".into(),
                    level: CheckLevel::Ok,
                    detail: "dev-8f3a1c20 -> inbox@orbit.example.com".into(),
                    hint: String::new(),
                },
                DoctorCheck {
                    name: "Signing key".into(),
                    level: CheckLevel::Ok,
                    detail: "file-p256, signs and verifies".into(),
                    hint: String::new(),
                },
                DoctorCheck {
                    name: "Orbit server".into(),
                    level: CheckLevel::Ok,
                    detail: "https://orbit.example.com reachable".into(),
                    hint: String::new(),
                },
            ],
            logs: vec![
                "2026-12-04T14:10:02Z  sweep: seen 4, delivered 2, skipped 0, pending 0".into(),
                "2026-12-04T14:11:02Z  sweep: seen 4, delivered 0, skipped 0, pending 0".into(),
                "2026-12-04T14:12:02Z  msoutlook-mcp: Graph token valid".into(),
            ],
        }
    }

    pub fn sample_unauthenticated() -> Self {
        let mut s = Self::sample_connected();
        s.outlook_auth = AuthStatus::NotAuthenticated;
        s.outlook_detail = "Sign in required".into();
        s.pending = 3;
        s.checks[1] = DoctorCheck {
            name: "Outlook auth".into(),
            level: CheckLevel::Fail,
            detail: "Not authenticated".into(),
            hint: "Run: msoutlook login".into(),
        };
        s.checks.push(DoctorCheck {
            name: "Delivery".into(),
            level: CheckLevel::Warn,
            detail: "3 item(s) waiting to retry".into(),
            hint: "Sign in to Outlook to resume delivery.".into(),
        });
        s
    }

    pub fn sample_unenrolled() -> Self {
        let mut s = Self::sample_connected();
        s.enrolled = false;
        s.installed = false;
        s.device_id.clear();
        s.server.clear();
        s.address.clear();
        s.delivered = 0;
        s.pending = 0;
        s.skipped = 0;
        s
    }

    fn local_fast() -> Self {
        let st = get_status();
        Self {
            enrolled: st.enrolled,
            installed: is_installed(),
            device_id: st.device_id,
            server: st.server,
            address: st.address,
            last_run: if st.enrolled { st.last_run } else { "never".into() },
            delivered: st.delivered,
            skipped: st.skipped,
            pending: st.pending,
            mcp_available: false,
            mcp_version: String::new(),
            outlook_auth: AuthStatus::Unknown,
            outlook_detail: "Checking msoutlook-mcp...".into(),
            checks: Vec::new(),
            logs: read_recent_logs(20),
        }
    }

    fn is_ready(&self) -> bool {
        self.enrolled && self.mcp_available && self.outlook_auth == AuthStatus::Authenticated
    }
}

#[derive(Clone, Debug, Default, PartialEq, Eq)]
enum UpdateCheckState {
    #[default]
    Idle,
    Checking,
    UpToDate(String),
    Available(String, String),
    Upgrading(String),
    Upgraded(String),
    Error(String),
}

#[derive(Clone)]
struct WorkerShared {
    latest: Option<(UiSnapshot, String)>,
    update_state: Option<(UpdateCheckState, String)>,
}

enum WorkerCmd {
    Refresh,
    SyncNow,
    Enroll {
        server: String,
        workspace_id: String,
        token: String,
        name: String,
    },
    UnenrollLocal,
    Install,
    Uninstall,
    CheckForUpdates,
    UpgradeNow,
}

#[derive(Clone, Copy, PartialEq, Eq, Default)]
enum Tab {
    #[default]
    Status,
    Diagnostics,
    Logs,
}

impl Tab {
    fn index(self) -> usize {
        match self {
            Tab::Status => 0,
            Tab::Diagnostics => 1,
            Tab::Logs => 2,
        }
    }

    fn from_index(idx: usize) -> Self {
        match idx {
            1 => Tab::Diagnostics,
            2 => Tab::Logs,
            _ => Tab::Status,
        }
    }
}

struct AppState {
    dark_override: Option<bool>,
    auto_sync: bool,
    auto_sync_flag: Arc<AtomicBool>,
    launch_at_login: bool,
    login_item_status: Option<LoginItemStatus>,
    login_item_seq: u64,
    confirm_unenroll: bool,
    tab: Tab,
    snap: UiSnapshot,
    update_state: UpdateCheckState,
    status_note: String,
    synthetic: bool,
    field_server: TextEdit,
    field_workspace: TextEdit,
    field_token: TextEdit,
    field_name: TextEdit,
    tx_cmd: Option<tokio::sync::mpsc::UnboundedSender<WorkerCmd>>,
    shared: Arc<Mutex<WorkerShared>>,
    tray: Option<Tray>,
    app_handle: Option<AppHandle<AppState>>,
}

impl Default for AppState {
    fn default() -> Self {
        Self {
            dark_override: Some(true),
            auto_sync: true,
            auto_sync_flag: Arc::new(AtomicBool::new(true)),
            launch_at_login: false,
            login_item_status: None,
            login_item_seq: 0,
            confirm_unenroll: false,
            tab: Tab::Status,
            snap: UiSnapshot::sample_connected(),
            update_state: UpdateCheckState::Idle,
            status_note: String::new(),
            synthetic: true,
            field_server: TextEdit::new(""),
            field_workspace: TextEdit::new(""),
            field_token: TextEdit::new(""),
            field_name: TextEdit::new(""),
            tx_cmd: None,
            shared: Arc::new(Mutex::new(WorkerShared {
                latest: None,
                update_state: None,
            })),
            tray: None,
            app_handle: None,
        }
    }
}

impl AppState {
    fn live_with_handle(handle: Option<AppHandle<AppState>>) -> Self {
        let (tx_cmd, mut rx_cmd) = tokio::sync::mpsc::unbounded_channel::<WorkerCmd>();
        let shared = Arc::new(Mutex::new(WorkerShared {
            latest: None,
            update_state: None,
        }));
        let shared_bg = Arc::clone(&shared);
        let auto_sync_flag = Arc::new(AtomicBool::new(true));
        let auto_sync_bg = Arc::clone(&auto_sync_flag);

        thread::spawn(move || {
            let Ok(rt) = tokio::runtime::Runtime::new() else {
                return;
            };
            rt.block_on(async move {
                let Ok(http) = Http::new() else { return };
                refresh_worker(&http, &shared_bg).await;
                let mut ticker = tokio::time::interval(Duration::from_secs(60));
                ticker.tick().await;
                loop {
                    tokio::select! {
                        maybe_cmd = rx_cmd.recv() => {
                            let Some(cmd) = maybe_cmd else { break };
                            match cmd {
                                WorkerCmd::Refresh => {
                                    refresh_worker(&http, &shared_bg).await;
                                }
                                WorkerCmd::SyncNow => {
                                    let note = match run_live_sweep(&http).await {
                                        Ok(msg) => msg,
                                        Err(e) => e,
                                    };
                                    let snap = collect_live_snapshot(&http).await;
                                    if let Ok(mut g) = shared_bg.lock() {
                                        g.latest = Some((snap, note));
                                    }
                                }
                                WorkerCmd::Enroll { server, workspace_id, token, name } => {
                                    let note = match run_live_enroll(&http, &server, &workspace_id, &token, &name).await {
                                        Ok(msg) => msg,
                                        Err(e) => e,
                                    };
                                    let snap = collect_live_snapshot(&http).await;
                                    if let Ok(mut g) = shared_bg.lock() {
                                        g.latest = Some((snap, note));
                                    }
                                }
                                WorkerCmd::UnenrollLocal => {
                                    let note = match run_live_unenroll(&http).await {
                                        Ok(msg) => msg,
                                        Err(e) => e,
                                    };
                                    let snap = collect_live_snapshot(&http).await;
                                    if let Ok(mut g) = shared_bg.lock() {
                                        g.latest = Some((snap, note));
                                    }
                                }
                                WorkerCmd::Install => {
                                    let note = match install_self() {
                                        Ok(p) => format!("Installed to {}", p.display()),
                                        Err(e) => e,
                                    };
                                    let snap = collect_live_snapshot(&http).await;
                                    if let Ok(mut g) = shared_bg.lock() {
                                        g.latest = Some((snap, note));
                                    }
                                }
                                WorkerCmd::Uninstall => {
                                    let note = match uninstall_self() {
                                        Ok(()) => "Uninstalled auto-start and binary".into(),
                                        Err(e) => e,
                                    };
                                    let snap = collect_live_snapshot(&http).await;
                                    if let Ok(mut g) = shared_bg.lock() {
                                        g.latest = Some((snap, note));
                                    }
                                }
                                WorkerCmd::CheckForUpdates => {
                                    let (u_state, note) = match check_for_updates(&http, None, None).await {
                                        Ok(UpdateCheckOutcome::UpToDate { current, .. }) => {
                                            let msg = format!("Up to date (v{current})");
                                            (UpdateCheckState::UpToDate(current), msg)
                                        }
                                        Ok(UpdateCheckOutcome::UpdateAvailable { release, .. }) => {
                                            let msg = format!("Update available: v{}", release.version);
                                            (UpdateCheckState::Available(release.version, release.tag_name), msg)
                                        }
                                        Ok(UpdateCheckOutcome::OlderTarget { current, .. }) => {
                                            let msg = format!("Up to date (v{current})");
                                            (UpdateCheckState::UpToDate(current), msg)
                                        }
                                        Err(e) => (UpdateCheckState::Error(e.clone()), e),
                                    };
                                    if let Ok(mut g) = shared_bg.lock() {
                                        g.update_state = Some((u_state, note));
                                    }
                                }
                                WorkerCmd::UpgradeNow => {
                                    let opts = UpgradeOptions::default();
                                    let (u_state, note) = match run_upgrade(&http, &opts).await {
                                        Ok(UpgradeOutcome::Upgraded { to, .. }) => {
                                            let msg = format!("Upgraded to v{to}; restart Torbit Bridge to apply");
                                            (UpdateCheckState::Upgraded(to), msg)
                                        }
                                        Ok(UpgradeOutcome::AlreadyOnVersion { version }) => {
                                            let msg = format!("Already on v{version}");
                                            (UpdateCheckState::UpToDate(version), msg)
                                        }
                                        Ok(UpgradeOutcome::Checked(_)) => {
                                            (UpdateCheckState::Idle, String::new())
                                        }
                                        Err(e) => (UpdateCheckState::Error(e.clone()), e),
                                    };
                                    if let Ok(mut g) = shared_bg.lock() {
                                        g.update_state = Some((u_state, note));
                                    }
                                }
                            }
                        }
                        _ = ticker.tick() => {
                            if auto_sync_bg.load(Ordering::Relaxed) {
                                if let Ok(msg) = run_live_sweep(&http).await {
                                    let snap = collect_live_snapshot(&http).await;
                                    if let Ok(mut g) = shared_bg.lock() {
                                        g.latest = Some((snap, msg));
                                    }
                                }
                            }
                        }
                    }
                }
            });
        });

        Self {
            dark_override: None,
            auto_sync: true,
            auto_sync_flag,
            launch_at_login: false,
            login_item_status: None,
            login_item_seq: 0,
            confirm_unenroll: false,
            tab: Tab::Status,
            snap: UiSnapshot::local_fast(),
            update_state: UpdateCheckState::Idle,
            status_note: String::new(),
            synthetic: false,
            field_server: TextEdit::new(""),
            field_workspace: TextEdit::new(""),
            field_token: TextEdit::new(""),
            field_name: TextEdit::new(""),
            tx_cmd: Some(tx_cmd),
            shared,
            tray: None,
            app_handle: handle,
        }
    }

    fn toggle_auto_sync(&mut self) {
        self.auto_sync = !self.auto_sync;
        self.auto_sync_flag.store(self.auto_sync, Ordering::Relaxed);
    }

    fn toggle_login_item(&mut self) {
        let target = !self.launch_at_login;
        self.launch_at_login = target;
        if self.synthetic {
            self.status_note = if target {
                "Login item enabled".into()
            } else {
                "Login item disabled".into()
            };
            return;
        }
        self.login_item_seq = self.login_item_seq.wrapping_add(1);
        let seq = self.login_item_seq;
        let Some(handle) = self.app_handle.clone() else {
            return;
        };
        let _ = rune::task::spawn("toggle login item", move || {
            let res = rune::set_login_item(target);
            handle.update(move |s, tx| {
                if s.login_item_seq != seq {
                    return;
                }
                match res {
                    Ok(status) => {
                        s.login_item_status = Some(status);
                        s.launch_at_login = status.is_enabled();
                        s.status_note = if status == LoginItemStatus::RequiresApproval {
                            "Approve Torbit Bridge in System Settings -> Login Items".into()
                        } else if s.launch_at_login {
                            "Start at login enabled".into()
                        } else {
                            "Start at login disabled".into()
                        };
                    }
                    Err(e) => {
                        s.launch_at_login = !target;
                        s.status_note = format!("Login item error: {e}");
                    }
                }
                tx.instant();
            });
        });
    }

    fn install(&mut self) {
        if self.synthetic {
            self.snap.installed = true;
            self.status_note = "Installed to ~/.local/share/bin/torbit-bridge".into();
            return;
        }
        if let Some(tx) = &self.tx_cmd {
            self.status_note = "Installing to ~/.local/share/bin...".into();
            let _ = tx.send(WorkerCmd::Install);
        }
    }

    fn uninstall(&mut self) {
        if self.synthetic {
            self.snap.installed = false;
            self.status_note = "Uninstalled auto-start and binary".into();
            return;
        }
        if let Some(tx) = &self.tx_cmd {
            self.status_note = "Uninstalling...".into();
            let _ = tx.send(WorkerCmd::Uninstall);
        }
    }

    fn refresh(&mut self) {
        if self.synthetic {
            self.status_note = "Checked".into();
        } else if let Some(tx) = &self.tx_cmd {
            self.status_note = "Checking...".into();
            let _ = tx.send(WorkerCmd::Refresh);
        }
    }

    fn trigger_sync(&mut self) {
        if self.synthetic {
            if !self.snap.is_ready() {
                self.status_note = "Sign in to Outlook first".into();
                return;
            }
            self.snap.delivered += 1;
            self.snap.last_run = "just now".into();
            self.status_note = "Delivered 1 item".into();
        } else if let Some(tx) = &self.tx_cmd {
            self.status_note = "Syncing...".into();
            let _ = tx.send(WorkerCmd::SyncNow);
        }
    }

    fn submit_enroll(&mut self) {
        let server = self.field_server.text.trim().to_string();
        let workspace_id = self.field_workspace.text.trim().to_string();
        let token = self.field_token.text.trim().to_string();
        let name = self.field_name.text.trim().to_string();

        if server.is_empty() || workspace_id.is_empty() || token.is_empty() {
            self.status_note = "Server URL, Workspace ID, and Token are required".into();
            return;
        }
        if self.synthetic {
            self.snap.enrolled = true;
            self.snap.server = server;
            self.snap.device_id = "dev-enrolled".into();
            self.snap.address = format!("mail@{workspace_id}.bridge.invalid");
            self.status_note = "Enrolled".into();
            return;
        }
        if let Some(tx) = &self.tx_cmd {
            self.status_note = "Enrolling device...".into();
            let _ = tx.send(WorkerCmd::Enroll {
                server,
                workspace_id,
                token,
                name,
            });
        }
    }

    fn confirm_unenroll_action(&mut self) {
        self.confirm_unenroll = false;
        if self.synthetic {
            self.snap.enrolled = false;
            self.snap.device_id.clear();
            self.snap.address.clear();
            self.status_note = "Device unenrolled".into();
            return;
        }
        if let Some(tx) = &self.tx_cmd {
            self.status_note = "Removing local enrollment...".into();
            let _ = tx.send(WorkerCmd::UnenrollLocal);
        }
    }

    fn poll_worker(&mut self) -> bool {
        if self.synthetic {
            return false;
        }
        let mut changed = false;
        if let Ok(mut g) = self.shared.lock() {
            if let Some((snap, note)) = g.latest.take() {
                self.snap = snap;
                self.status_note = note;
                changed = true;
            }
            if let Some((u_state, note)) = g.update_state.take() {
                self.update_state = u_state;
                if !note.is_empty() {
                    self.status_note = note;
                }
                changed = true;
            }
        }
        changed
    }

    fn check_for_updates(&mut self) {
        if self.synthetic {
            self.update_state = UpdateCheckState::Available("0.5.2".into(), "torbit-v0.5.2".into());
            self.status_note = "Update available: v0.5.2".into();
            return;
        }
        if let Some(tx) = &self.tx_cmd {
            self.update_state = UpdateCheckState::Checking;
            self.status_note = "Checking for updates...".into();
            let _ = tx.send(WorkerCmd::CheckForUpdates);
        }
    }

    fn trigger_upgrade(&mut self) {
        let target_ver = match &self.update_state {
            UpdateCheckState::Available(v, _) => v.clone(),
            _ => "latest".into(),
        };
        if self.synthetic {
            self.update_state = UpdateCheckState::Upgraded(target_ver.clone());
            self.status_note = format!("Upgraded to v{target_ver}; restart to apply");
            return;
        }
        if let Some(tx) = &self.tx_cmd {
            self.update_state = UpdateCheckState::Upgrading(target_ver);
            self.status_note = "Downloading and verifying update...".into();
            let _ = tx.send(WorkerCmd::UpgradeNow);
        }
    }
}

async fn refresh_worker(http: &Http, shared: &Arc<Mutex<WorkerShared>>) {
    let snap = collect_live_snapshot(http).await;
    if let Ok(mut g) = shared.lock() {
        g.latest = Some((snap, String::new()));
    }
}

async fn collect_live_snapshot(http: &Http) -> UiSnapshot {
    let mut snap = UiSnapshot::local_fast();
    let mcp = read_mcp_health().await;
    snap.mcp_available = mcp.available;
    snap.mcp_version = mcp.version.unwrap_or_default();
    snap.outlook_auth = mcp.auth_status.clone();
    snap.outlook_detail = if !mcp.available {
        mcp.error.unwrap_or_else(|| "msoutlook-mcp not found".into())
    } else {
        match mcp.auth_status {
            AuthStatus::Authenticated => format!("Connected (v{})", snap.mcp_version),
            AuthStatus::NeedsRefresh => "Session present (will refresh)".into(),
            AuthStatus::NotAuthenticated => "Not signed in".into(),
            AuthStatus::Unknown => "Unavailable".into(),
        }
    };
    snap.checks = diagnose(http).await;
    snap.logs = read_recent_logs(20);
    snap
}

async fn run_live_sweep(http: &Http) -> Result<String, String> {
    let cfg = read_config()?.ok_or_else(|| "Not enrolled".to_string())?;
    let signer = FileKeyStore::open_default()?.open(&cfg.key_name)?;
    let adapter = McpOutlookAdapter::connect(Duration::from_secs(120)).map_err(|e| e.message)?;
    let mut engine = Engine::new(http.clone(), cfg, signer, adapter);
    let res = engine.run_once().await;
    engine.close().await;
    let r = res?;
    Ok(format!("Delivered {}, pending {}", r.delivered, r.pending))
}

async fn run_live_enroll(
    http: &Http,
    server: &str,
    workspace_id: &str,
    token: &str,
    name: &str,
) -> Result<String, String> {
    let keys = FileKeyStore::open_default()?;
    let cred = if token.starts_with("orb_") {
        Credential::Api(token.to_string())
    } else {
        Credential::Session(token.to_string())
    };
    let name_opt = if name.is_empty() { None } else { Some(name) };
    let cfg = enroll(http, &keys, server, workspace_id, name_opt, &cred, true).await?;
    Ok(format!("Enrolled {}", cfg.device_id))
}

async fn run_live_unenroll(http: &Http) -> Result<String, String> {
    let keys = FileKeyStore::open_default()?;
    revoke(http, &keys, None, true).await?;
    Ok("Local enrollment removed".into())
}

fn status_badge(key: &str, label_text: &str, level: CheckLevel, k: &Kit) -> El {
    let variant = match level {
        CheckLevel::Ok => BadgeVariant::Accent,
        CheckLevel::Warn => BadgeVariant::Subtle,
        CheckLevel::Fail => BadgeVariant::Neutral,
    };
    el().key(key).child(Badge::new(label_text).variant(variant).standard().build(k))
}

fn enroll_card(s: &AppState, k: &Kit) -> El {
    let note = if s.status_note.is_empty() {
        "Enter your Orbit server URL, workspace ID, and session or API token."
    } else {
        &s.status_note
    };
    let server_field = Field::new()
        .label("Orbit Server URL")
        .control(
            TextInput::new(&s.field_server)
                .label("Orbit Server URL")
                .placeholder("https://orbit.example.com")
                .width(None)
                .on_edit(|s: &mut AppState| &mut s.field_server)
                .build(k),
        )
        .build(k);

    let ws_field = Field::new()
        .label("Workspace ID")
        .control(
            TextInput::new(&s.field_workspace)
                .label("Workspace ID")
                .placeholder("ws-...")
                .width(None)
                .on_edit(|s: &mut AppState| &mut s.field_workspace)
                .build(k),
        )
        .build(k);

    let name_field = Field::new()
        .label("Device Name (optional)")
        .control(
            TextInput::new(&s.field_name)
                .label("Device Name")
                .placeholder("Work Laptop")
                .width(None)
                .on_edit(|s: &mut AppState| &mut s.field_name)
                .build(k),
        )
        .build(k);

    let token_field = Field::new()
        .label("Session Cookie or API Token")
        .control(
            TextInput::new(&s.field_token)
                .label("Session Cookie or API Token")
                .placeholder("__Host-orbit_session or orb_...")
                .secure()
                .width(None)
                .on_edit(|s: &mut AppState| &mut s.field_token)
                .build(k),
        )
        .build(k);

    Card::new()
        .child(
            col()
                .key("enroll-card")
                .w_full()
                .gap(10.0)
                .child(text("Connect to Orbit").font(k.ty.body_medium).color(k.c.text_strong))
                .child(server_field)
                .child(
                    row()
                        .w_full()
                        .gap(10.0)
                        .child(el().grow(1.0).min_w(0.0).child(ws_field))
                        .child(el().grow(1.0).min_w(0.0).child(name_field)),
                )
                .child(token_field)
                .child(
                    row()
                        .w_full()
                        .gap(12.0)
                        .justify_between()
                        .items_center()
                        .child(
                            el().grow(1.0)
                                .min_w(0.0)
                                .child(text(note).font(k.ty.small).color(k.c.text_weak).wrap()),
                        )
                        .child(
                            el().key("enroll-btn").child(
                                Button::new("Enroll Device")
                                    .variant(ButtonVariant::Submit)
                                    .control_size(ControlSize::Regular)
                                    .on_press(|s: &mut AppState| s.submit_enroll())
                                    .build(k),
                            ),
                        ),
                ),
        )
        .build(k)
}

fn install_card(s: &AppState, k: &Kit) -> El {
    let install_sub = if s.snap.installed {
        "Installed in ~/.local/share/bin (starts automatically)"
    } else {
        "Install to ~/.local/share/bin and register auto-start"
    };
    let install_btn = if s.snap.installed {
        el().key("uninstall-btn").child(
            Button::new("Uninstall")
                .variant(ButtonVariant::Neutral)
                .control_size(ControlSize::Regular)
                .on_press(|s: &mut AppState| s.uninstall())
                .build(k),
        )
    } else {
        el().key("install-btn").child(
            Button::new("Install")
                .variant(ButtonVariant::Neutral)
                .control_size(ControlSize::Regular)
                .on_press(|s: &mut AppState| s.install())
                .build(k),
        )
    };

    let login_sub = if s.login_item_status == Some(LoginItemStatus::RequiresApproval) {
        "Approval needed in System Settings -> Login Items"
    } else {
        "Launch background menu bar app at sign-in"
    };

    let mut content = col()
        .key("management-card")
        .w_full()
        .gap(10.0)
        .child(
            row()
                .w_full()
                .gap(12.0)
                .justify_between()
                .items_center()
                .child(
                    col()
                        .grow(1.0)
                        .min_w(0.0)
                        .gap(2.0)
                        .child(text("Background install").font(k.ty.ui_medium).color(k.c.text_strong))
                        .child(text(install_sub).font(k.ty.small).color(k.c.text_weak).wrap()),
                )
                .child(install_btn),
        )
        .child(Divider::horizontal().build(k))
        .child(
            row()
                .w_full()
                .gap(12.0)
                .justify_between()
                .items_center()
                .child(
                    col()
                        .grow(1.0)
                        .min_w(0.0)
                        .gap(2.0)
                        .child(text("Start at login").font(k.ty.ui_medium).color(k.c.text_strong))
                        .child(text(login_sub).font(k.ty.small).color(k.c.text_weak).wrap()),
                )
                .child(
                    el().key("login-switch").child(
                        Switch::new(s.launch_at_login)
                            .label("Start at login")
                            .on_toggle(|s: &mut AppState| s.toggle_login_item())
                            .build(k),
                    ),
                ),
        );

    let update_sub = match &s.update_state {
        UpdateCheckState::Idle => "Check GitHub releases for a newer version".to_string(),
        UpdateCheckState::Checking => "Checking GitHub releases...".to_string(),
        UpdateCheckState::UpToDate(v) => format!("Up to date (v{v})"),
        UpdateCheckState::Available(v, _) => format!("Update available: v{v}"),
        UpdateCheckState::Upgrading(v) => format!("Downloading and verifying v{v}..."),
        UpdateCheckState::Upgraded(v) => format!("Upgraded to v{v}. Restart to apply."),
        UpdateCheckState::Error(e) => e.clone(),
    };
    let update_action = match &s.update_state {
        UpdateCheckState::Available(_, _) => el().key("upgrade-btn").child(
            Button::new("Upgrade")
                .variant(ButtonVariant::Submit)
                .control_size(ControlSize::Regular)
                .on_press(|s: &mut AppState| s.trigger_upgrade())
                .build(k),
        ),
        UpdateCheckState::Checking => el().key("check-updates-btn").child(
            Button::new("Checking...")
                .variant(ButtonVariant::Neutral)
                .control_size(ControlSize::Regular)
                .build(k),
        ),
        UpdateCheckState::Upgrading(_) => el().key("upgrade-btn").child(
            Button::new("Upgrading...")
                .variant(ButtonVariant::Neutral)
                .control_size(ControlSize::Regular)
                .build(k),
        ),
        _ => el().key("check-updates-btn").child(
            Button::new("Check for Updates")
                .variant(ButtonVariant::Neutral)
                .control_size(ControlSize::Regular)
                .on_press(|s: &mut AppState| s.check_for_updates())
                .build(k),
        ),
    };

    content = content.child(Divider::horizontal().build(k)).child(
        row()
            .w_full()
            .gap(12.0)
            .justify_between()
            .items_center()
            .child(
                col()
                    .grow(1.0)
                    .min_w(0.0)
                    .gap(2.0)
                    .child(
                        text(format!("Software update (v{})", env!("CARGO_PKG_VERSION")))
                            .font(k.ty.ui_medium)
                            .color(k.c.text_strong),
                    )
                    .child(text(update_sub).font(k.ty.small).color(k.c.text_weak).wrap()),
            )
            .child(update_action),
    );

    if s.snap.enrolled {
        content = content.child(Divider::horizontal().build(k)).child(
            row()
                .w_full()
                .gap(12.0)
                .justify_between()
                .items_center()
                .child(
                    text("Remove local device key & enrollment")
                        .font(k.ty.small)
                        .color(k.c.text_weak),
                )
                .child(if s.confirm_unenroll {
                    row()
                        .gap(6.0)
                        .child(
                            el().key("unenroll-cancel").child(
                                Button::new("Cancel")
                                    .variant(ButtonVariant::Ghost)
                                    .control_size(ControlSize::Regular)
                                    .on_press(|s: &mut AppState| s.confirm_unenroll = false)
                                    .build(k),
                            ),
                        )
                        .child(
                            el().key("unenroll-confirm").child(
                                Button::new("Confirm")
                                    .variant(ButtonVariant::Danger)
                                    .control_size(ControlSize::Regular)
                                    .on_press(|s: &mut AppState| s.confirm_unenroll_action())
                                    .build(k),
                            ),
                        )
                } else {
                    el().key("unenroll-btn").child(
                        Button::new("Unenroll")
                            .variant(ButtonVariant::Ghost)
                            .control_size(ControlSize::Regular)
                            .on_press(|s: &mut AppState| s.confirm_unenroll = true)
                            .build(k),
                    )
                }),
        );
    }

    Card::new().child(content).build(k)
}

fn status_pane(s: &AppState, k: &Kit) -> El {
    let outlook_level = match s.snap.outlook_auth {
        AuthStatus::Authenticated => CheckLevel::Ok,
        AuthStatus::NeedsRefresh => CheckLevel::Warn,
        _ => CheckLevel::Fail,
    };

    let outlook_row = row()
        .key("outlook-row")
        .w_full()
        .gap(12.0)
        .justify_between()
        .items_center()
        .child(
            col()
                .grow(1.0)
                .min_w(0.0)
                .gap(2.0)
                .child(text("Outlook").font(k.ty.ui_medium).color(k.c.text_strong))
                .child(text(&s.snap.outlook_detail).font(k.ty.small).color(k.c.text_weak).wrap()),
        )
        .child(status_badge("auth-pill", s.snap.outlook_auth.label(), outlook_level, k));

    let root = col().key("overview-pane").w_full().gap(10.0);

    if !s.snap.enrolled {
        let outlook_card = Card::new().child(outlook_row).build(k);
        return root.child(outlook_card).child(enroll_card(s, k)).child(install_card(s, k));
    }

    let orbit_sub = format!("{} ({})", s.snap.address, s.snap.device_id);
    let orbit_row = row()
        .key("orbit-row")
        .w_full()
        .gap(12.0)
        .justify_between()
        .items_center()
        .child(
            col()
                .grow(1.0)
                .min_w(0.0)
                .gap(2.0)
                .child(text("Orbit").font(k.ty.ui_medium).color(k.c.text_strong))
                .child(text(&orbit_sub).font(k.ty.small).color(k.c.text_weak).wrap()),
        )
        .child(status_badge("enroll-pill", "Enrolled", CheckLevel::Ok, k));

    let primary_action = if s.snap.is_ready() {
        el().key("sync-btn").child(
            Button::new("Sync Now")
                .variant(ButtonVariant::Submit)
                .control_size(ControlSize::Regular)
                .on_press(|s: &mut AppState| s.trigger_sync())
                .build(k),
        )
    } else {
        el().key("recheck-btn").child(
            Button::new("Recheck")
                .variant(ButtonVariant::Submit)
                .control_size(ControlSize::Regular)
                .on_press(|s: &mut AppState| s.refresh())
                .build(k),
        )
    };

    let hint_text = if !s.status_note.is_empty() {
        s.status_note.clone()
    } else if !s.snap.mcp_available {
        "Install msoutlook-mcp >= 0.3.0 and run `msoutlook login`".into()
    } else if s.snap.outlook_auth != AuthStatus::Authenticated {
        "Run `msoutlook login` to sign in".into()
    } else {
        format!("Last sweep: {}", s.snap.last_run)
    };
    let action_row = row()
        .key("action-row")
        .w_full()
        .gap(12.0)
        .justify_between()
        .items_center()
        .child(
            el().grow(1.0)
                .min_w(0.0)
                .child(text(&hint_text).font(k.ty.small.mono()).color(k.c.text_weak).wrap()),
        )
        .child(primary_action);

    let main_card = Card::new()
        .child(
            col()
                .w_full()
                .gap(10.0)
                .child(outlook_row)
                .child(Divider::horizontal().build(k))
                .child(orbit_row)
                .child(Divider::horizontal().build(k))
                .child(action_row),
        )
        .build(k);

    let stats = row()
        .key("stats-row")
        .w_full()
        .gap(10.0)
        .child(stat_tile("stat-delivered", "Delivered", s.snap.delivered, k))
        .child(stat_tile("stat-pending", "Pending", s.snap.pending, k))
        .child(stat_tile("stat-skipped", "Skipped", s.snap.skipped, k));

    root.child(main_card).child(stats).child(install_card(s, k))
}

fn stat_tile(key: &str, label_text: &str, value: usize, k: &Kit) -> El {
    el().key(key).grow(1.0).child(
        Card::new()
            .child(
                col()
                    .w_full()
                    .gap(2.0)
                    .child(text(label_text).font(k.ty.small).color(k.c.text_weak))
                    .child(text(value.to_string()).font(k.ty.body_medium).color(k.c.text_strong)),
            )
            .build(k),
    )
}

fn diagnostics_pane(s: &AppState, k: &Kit) -> El {
    let mut list = col().key("doctor-pane").w_full().gap(8.0).child(
        row()
            .w_full()
            .justify_between()
            .items_center()
            .child(text("Health Checks").font(k.ty.small_medium).color(k.c.text_weak))
            .child(
                el().key("run-doctor-btn").child(
                    Button::new("Run Checks")
                        .variant(ButtonVariant::Neutral)
                        .control_size(ControlSize::Regular)
                        .on_press(|s: &mut AppState| s.refresh())
                        .build(k),
                ),
            ),
    );
    for (idx, c) in s.snap.checks.iter().enumerate() {
        let tag = match c.level {
            CheckLevel::Ok => "OK",
            CheckLevel::Warn => "WARN",
            CheckLevel::Fail => "FAIL",
        };
        let mut inner = col()
            .key(format!("check-{idx}"))
            .w_full()
            .gap(2.0)
            .child(
                row()
                    .w_full()
                    .justify_between()
                    .items_center()
                    .child(text(&c.name).font(k.ty.ui_medium).color(k.c.text_strong))
                    .child(status_badge(&format!("check-pill-{idx}"), tag, c.level.clone(), k)),
            )
            .child(text(&c.detail).font(k.ty.small).color(k.c.text_weak).wrap());
        if !c.hint.is_empty() {
            inner = inner.child(text(&c.hint).font(k.ty.small.mono()).color(k.c.bg_accent).wrap());
        }
        list = list.child(Card::new().child(inner).build(k));
    }
    list
}

fn logs_pane(s: &AppState, k: &Kit) -> El {
    let mut box_el = col()
        .key("logs-pane")
        .w_full()
        .gap(8.0)
        .child(
            row()
                .w_full()
                .justify_between()
                .items_center()
                .child(text("Bridge Log").font(k.ty.small_medium).color(k.c.text_weak))
                .child(
                    el().key("refresh-logs-btn").child(
                        Button::new("Refresh")
                            .variant(ButtonVariant::Neutral)
                            .control_size(ControlSize::Regular)
                            .on_press(|s: &mut AppState| s.refresh())
                            .build(k),
                    ),
                ),
        )
        .child(Divider::horizontal().build(k));

    if s.snap.logs.is_empty() {
        box_el = box_el.child(text("No log entries yet.").font(k.ty.small).color(k.c.text_weak));
    } else {
        for (i, line) in s.snap.logs.iter().enumerate() {
            box_el = box_el.child(
                text(line)
                    .key(format!("log-line-{i}"))
                    .font(k.ty.small.mono())
                    .color(k.c.text_base)
                    .wrap(),
            );
        }
    }
    Card::new().child(box_el).build(k)
}

fn view(s: &AppState, cx: &mut Cx<AppState>) -> El {
    let dark = s.dark_override.unwrap_or_else(|| cx.system_dark());
    let k = rune_theme_opencode::kit(dark);
    let insets = cx.chrome_insets();
    let leading = if insets.leading > 0.0 { insets.leading + 14.0 } else { 16.0 };
    let trailing = insets.trailing.max(16.0);

    let titlebar = row()
        .key("titlebar")
        .w_full()
        .h(40.0)
        .pl(leading)
        .pr(trailing)
        .items_center()
        .justify_between()
        .window_drag()
        .child(text("Torbit Bridge").font(k.ty.ui_medium).color(k.c.text_strong))
        .child(
            el().key("switch").child(
                Switch::new(s.auto_sync)
                    .label("Auto-sync")
                    .on_toggle(|s: &mut AppState| s.toggle_auto_sync())
                    .build(k),
            ),
        );

    let tabs = SegmentedControl::new(&["Status", "Diagnostics", "Logs"], Some(s.tab.index()))
        .as_tabs()
        .width(None)
        .on_pick(|s: &mut AppState, idx, _tx| s.tab = Tab::from_index(idx))
        .build(k);

    let body = match s.tab {
        Tab::Status => status_pane(s, k),
        Tab::Diagnostics => diagnostics_pane(s, k),
        Tab::Logs => logs_pane(s, k),
    };

    col()
        .w_full()
        .h_full()
        .fill(k.c.bg_base)
        .child(titlebar)
        .child(Divider::horizontal().build(k))
        .child(
            col()
                .w_full()
                .grow(1.0)
                .padding(16.0)
                .gap(12.0)
                .child(tabs)
                .child(body)
                .child(spacer()),
        )
}

fn make_tray_icon() -> TrayIcon {
    let mut rgba = vec![0u8; 16 * 16 * 4];
    for y in 3..=12 {
        for x in 1..=14 {
            let border = y == 3 || y == 12 || x == 1 || x == 14;
            let diag_l = (4..=8).contains(&y) && x == (y - 2);
            let diag_r = (4..=8).contains(&y) && x == (17 - y);
            let center = y == 8 && (x == 7 || x == 8);
            if border || diag_l || diag_r || center {
                let idx = (y * 16 + x) * 4;
                rgba[idx] = 255;
                rgba[idx + 1] = 255;
                rgba[idx + 2] = 255;
                rgba[idx + 3] = 255;
            }
        }
    }
    TrayIcon::rgba(16, 16, rgba).template(true)
}

pub fn run_ui() {
    rune::set_app_id("dev.torbit.bridge");
    let mut spec = AppSpec::new("Torbit Mail Bridge", (560.0, 620.0), AppState::default, view);
    spec.fonts = rune_theme_opencode::FONTS;
    spec.poll = Some(|s: &mut AppState, _dt, _tx| s.poll_worker());
    spec.scenes = &[
        ("overview", |s| *s = AppState::default()),
        ("enroll", |s| {
            *s = AppState::default();
            s.snap = UiSnapshot::sample_unenrolled();
        }),
        ("unauthenticated", |s| {
            *s = AppState::default();
            s.snap = UiSnapshot::sample_unauthenticated();
        }),
        ("doctor", |s| {
            *s = AppState::default();
            s.tab = Tab::Diagnostics;
            s.snap = UiSnapshot::sample_unauthenticated();
        }),
        ("logs", |s| {
            *s = AppState::default();
            s.tab = Tab::Logs;
        }),
        ("light", |s| {
            *s = AppState::default();
            s.dark_override = Some(false);
        }),
    ];

    let app = App::new(spec).keep_running();
    let handle = app.handle();
    let init_handle = handle.clone();
    let ready_handle = handle.clone();

    app.init(move || AppState::live_with_handle(Some(init_handle)))
        .on_ready(move |_| {
            let tray_handle = ready_handle.clone();
            let tray_menu = vec![
                TrayItem::action("show", "Show Torbit Bridge"),
                TrayItem::action("sync", "Sync Now"),
                TrayItem::Separator,
                TrayItem::action("quit", "Quit"),
            ];
            let tray = Tray::new(
                TraySpec::new("dev.torbit.bridge", "Torbit Bridge", make_tray_icon())
                    .tooltip("Torbit Mail Bridge")
                    .menu(tray_menu),
                move |ev| match ev {
                    TrayEvent::Activate { .. } => tray_handle.show(),
                    TrayEvent::Menu(id) => match id.as_str() {
                        "show" => tray_handle.show(),
                        "sync" => tray_handle.update(|s, _| s.trigger_sync()),
                        "quit" => tray_handle.quit(),
                        _ => {}
                    },
                    _ => {}
                },
            )
            .ok();

            let login_handle = ready_handle.clone();
            ready_handle.update(move |s, _| {
                s.tray = tray;
            });

            let _ = rune::task::spawn("check login item status", move || {
                let status = rune::login_item_status();
                login_handle.update(move |s, tx| {
                    if s.login_item_seq == 0 {
                        s.login_item_status = Some(status);
                        if status.is_supported() {
                            s.launch_at_login = status.is_enabled();
                        }
                        tx.instant();
                    }
                });
            });
        })
        .run();
}

#[cfg(test)]
mod tests {
    use super::*;
    use rune::{Env, Runtime};

    #[test]
    fn auto_sync_switch_toggles_and_tabs_navigate_headlessly() {
        let env = Env {
            system_dark: true,
            scale: 2.0,
        };
        let mut rt = Runtime::new(AppState::default(), view, (560.0, 620.0), env);
        rt.frame(0.0);

        assert!(rt.find("overview-pane").is_some());
        assert!(rt.find("sync-btn").is_some());

        let (sx, sy) = rt.find("switch").unwrap();
        rt.pointer_down(sx, sy);
        rt.pointer_up(sx, sy);
        for _ in 0..10 {
            rt.frame(1.0 / 60.0);
        }
        assert!(!rt.state.auto_sync);

        rt.update(|s, _| s.tab = Tab::Diagnostics);
        rt.frame(1.0 / 60.0);
        assert!(rt.find("doctor-pane").is_some());
        assert!(rt.find("check-0").is_some());

        rt.update(|s, _| s.tab = Tab::Logs);
        rt.frame(1.0 / 60.0);
        assert!(rt.find("logs-pane").is_some());
        assert!(rt.find("log-line-0").is_some());
    }

    #[test]
    fn sync_button_increments_delivered_when_authenticated() {
        let env = Env {
            system_dark: true,
            scale: 2.0,
        };
        let mut rt = Runtime::new(AppState::default(), view, (560.0, 620.0), env);
        rt.frame(0.0);

        let before = rt.state.snap.delivered;
        let (bx, by) = rt.find("sync-btn").unwrap();
        rt.pointer_down(bx, by);
        rt.pointer_up(bx, by);
        rt.frame(1.0 / 60.0);
        assert_eq!(rt.state.snap.delivered, before + 1);
    }

    #[test]
    fn long_error_text_wraps_without_pushing_status_pill_offscreen() {
        let env = Env {
            system_dark: false,
            scale: 2.0,
        };
        let mut state = AppState::default();
        state.snap.mcp_available = false;
        state.snap.outlook_auth = AuthStatus::Unknown;
        state.snap.outlook_detail =
            "msoutlook-mcp exited without answering (ensure msoutlook-mcp >= 0.3.0 is installed)".into();
        let mut rt = Runtime::new(state, view, (560.0, 620.0), env);
        rt.frame(0.0);

        let (rect, _) = rt.presented("auth-pill").unwrap();
        assert!(rect[0] + rect[2] <= 544.0, "auth-pill must stay inside card: {rect:?}");
    }

    #[test]
    fn enroll_form_and_install_uninstall_work_headlessly() {
        let env = Env {
            system_dark: true,
            scale: 2.0,
        };
        let mut rt = Runtime::new(AppState::default(), view, (560.0, 620.0), env);
        rt.frame(0.0);

        let (ix, iy) = rt.find("uninstall-btn").unwrap();
        rt.pointer_down(ix, iy);
        rt.pointer_up(ix, iy);
        rt.frame(1.0 / 60.0);
        assert!(!rt.state.snap.installed);
        assert!(rt.find("install-btn").is_some());

        let (ux, uy) = rt.find("unenroll-btn").unwrap();
        rt.pointer_down(ux, uy);
        rt.pointer_up(ux, uy);
        rt.frame(1.0 / 60.0);
        assert!(rt.state.confirm_unenroll);

        let (cx, cy) = rt.find("unenroll-confirm").unwrap();
        rt.pointer_down(cx, cy);
        rt.pointer_up(cx, cy);
        rt.frame(1.0 / 60.0);
        assert!(!rt.state.snap.enrolled);
        assert!(rt.find("enroll-card").is_some());
        assert!(rt.find("enroll-btn").is_some());
    }

    #[test]
    fn check_for_updates_and_upgrade_work_headlessly() {
        let env = Env {
            system_dark: true,
            scale: 2.0,
        };
        let mut rt = Runtime::new(AppState::default(), view, (560.0, 620.0), env);
        rt.frame(0.0);

        let (cx, cy) = rt.find("check-updates-btn").unwrap();
        rt.pointer_down(cx, cy);
        rt.pointer_up(cx, cy);
        rt.frame(1.0 / 60.0);
        assert_eq!(
            rt.state.update_state,
            UpdateCheckState::Available("0.5.2".into(), "torbit-v0.5.2".into())
        );

        let (ux, uy) = rt.find("upgrade-btn").unwrap();
        rt.pointer_down(ux, uy);
        rt.pointer_up(ux, uy);
        rt.frame(1.0 / 60.0);
        assert_eq!(
            rt.state.update_state,
            UpdateCheckState::Upgraded("0.5.2".into())
        );
    }
}
