use chrono::{DateTime, Utc};
use std::env;
use std::io::{self, Write};
use std::time::Duration;
use tokio::time::sleep;

use crate::doctor::{CheckLevel, diagnose, worst};
use crate::enroll::{Credential, enroll, revoke};
use crate::http::Http;
use crate::install::{install_self, uninstall_self};
use crate::mcp::McpOutlookAdapter;
use crate::sign::FileKeyStore;
use crate::state::{NOT_ENROLLED, logf, read_config, read_recent_logs};
use crate::sweep::{Engine, get_status};
use crate::upgrade::{UpdateCheckOutcome, UpgradeOptions, UpgradeOutcome, run_upgrade};

pub fn is_cli_command(arg: Option<&str>) -> bool {
    matches!(
        arg,
        Some(
            "setup"
                | "install"
                | "uninstall"
                | "upgrade"
                | "doctor"
                | "status"
                | "run"
                | "backfill"
                | "revoke"
                | "logs"
                | "version"
                | "help"
                | "-h"
                | "--help"
                | "-v"
                | "--version"
        )
    )
}

fn usage() {
    let v = env!("CARGO_PKG_VERSION");
    println!("torbit-bridge {v} - Outlook to Torbit/Orbit mail bridge (Rust + Rune + msoutlook-mcp)\n");
    println!("Usage: torbit-bridge [command] [flags]\n");
    println!("Run with no command to launch the Rune desktop UI.\n");
    println!("Commands:");
    println!("  setup      Enroll this PC with Orbit and verify msoutlook-mcp");
    println!("  install    Copy torbit-bridge to ~/.local/share/bin and register auto-start");
    println!("  uninstall  Remove auto-start registration and ~/.local/share/bin/torbit-bridge");
    println!("  upgrade    Check for or install a torbit-bridge release from GitHub");
    println!("  doctor     Check msoutlook-mcp, Outlook auth, enrollment, key, Orbit, and clock");
    println!("  status     Show device, key, last run, and delivery counts");
    println!("  run        Deliver mail in the foreground on an interval");
    println!("  backfill   Deliver inbox mail received since a date, once");
    println!("  revoke     Revoke this device in Orbit and delete local key and data");
    println!("  logs       Show recent bridge.log lines");
    println!("  version    Print the version");
}

fn prompt(label: &str) -> Result<String, String> {
    print!("{label}: ");
    io::stdout().flush().map_err(|e| e.to_string())?;
    let mut line = String::new();
    io::stdin().read_line(&mut line).map_err(|e| e.to_string())?;
    Ok(line.trim().to_string())
}

fn flag_val(args: &[String], name: &str) -> Option<String> {
    let key = format!("--{name}");
    for (i, a) in args.iter().enumerate() {
        if a == &key {
            return args.get(i + 1).cloned();
        }
        if let Some(rest) = a.strip_prefix(&format!("{key}=")) {
            return Some(rest.to_string());
        }
    }
    None
}

fn has_flag(args: &[String], name: &str) -> bool {
    let key = format!("--{name}");
    args.iter().any(|a| a == &key)
}

fn resolve_credential(args: &[String]) -> Result<Credential, String> {
    if let Some(tok) = flag_val(args, "api-token").or_else(|| env::var("TORBIT_API_TOKEN").ok()) {
        if !tok.trim().is_empty() {
            return Ok(Credential::Api(tok.trim().to_string()));
        }
    }
    if let Some(tok) = flag_val(args, "session-token").or_else(|| env::var("TORBIT_SESSION_TOKEN").ok()) {
        if !tok.trim().is_empty() {
            return Ok(Credential::Session(tok.trim().to_string()));
        }
    }
    let val = prompt("Orbit session token (__Host-orbit_session)")?;
    if val.is_empty() {
        return Err("no credential provided".into());
    }
    Ok(Credential::Session(val))
}

pub fn run_cli(args: &[String]) -> i32 {
    let Some(cmd) = args.first().map(|s| s.as_str()) else {
        usage();
        return 0;
    };
    let rest = &args[1..];

    match cmd {
        "help" | "-h" | "--help" => {
            usage();
            0
        }
        "version" | "-v" | "--version" => {
            if has_flag(rest, "short") {
                println!("{}", env!("CARGO_PKG_VERSION"));
            } else {
                println!(
                    "torbit-bridge {} ({}/{})",
                    env!("CARGO_PKG_VERSION"),
                    env::consts::OS,
                    env::consts::ARCH
                );
            }
            0
        }
        "install" => match install_self() {
            Ok(dest) => {
                println!("Installed to {} and registered auto-start.", dest.display());
                0
            }
            Err(e) => {
                eprintln!("torbit-bridge: {e}");
                1
            }
        },
        "uninstall" => match uninstall_self() {
            Ok(()) => {
                println!("Uninstalled auto-start registration and binary.");
                0
            }
            Err(e) => {
                eprintln!("torbit-bridge: {e}");
                1
            }
        },
        "status" => {
            let s = get_status();
            if !s.enrolled {
                println!("Not enrolled. Run: torbit-bridge setup");
                return 0;
            }
            println!("Device:    {}", s.device_id);
            println!("Server:    {}", s.server);
            println!("Address:   {}", s.address);
            println!(
                "Key:       {} ({})",
                s.key_provider,
                if s.key_present { "present" } else { "MISSING; enroll again" }
            );
            println!("Last run:  {}", s.last_run);
            println!("Delivered: {}   Skipped: {}   Pending: {}", s.delivered, s.skipped, s.pending);
            println!("Version:   {}", env!("CARGO_PKG_VERSION"));
            0
        }
        "logs" => {
            let n = flag_val(rest, "n")
                .and_then(|s| s.parse::<usize>().ok())
                .unwrap_or(40);
            let lines = read_recent_logs(n);
            if lines.is_empty() {
                eprintln!("no log entries yet");
                return 1;
            }
            for l in lines {
                println!("{l}");
            }
            0
        }
        _ => {
            let rt = match tokio::runtime::Runtime::new() {
                Ok(r) => r,
                Err(e) => {
                    eprintln!("torbit-bridge: failed to start tokio runtime: {e}");
                    return 1;
                }
            };
            rt.block_on(run_async_cli(cmd, rest))
        }
    }
}

async fn run_async_cli(cmd: &str, args: &[String]) -> i32 {
    let http = match Http::new() {
        Ok(h) => h,
        Err(e) => {
            eprintln!("torbit-bridge: {e}");
            return 1;
        }
    };

    match cmd {
        "doctor" => {
            println!("torbit-bridge {} on {}/{}\n", env!("CARGO_PKG_VERSION"), env::consts::OS, env::consts::ARCH);
            let checks = diagnose(&http).await;
            for c in &checks {
                let tag = match c.level {
                    CheckLevel::Ok => " ok ",
                    CheckLevel::Warn => "warn",
                    CheckLevel::Fail => "fail",
                };
                println!("[{tag}] {:<16} {}", c.name, c.detail);
                if !c.hint.is_empty() {
                    println!("       -> {}", c.hint);
                }
            }
            if worst(&checks) == CheckLevel::Fail { 1 } else { 0 }
        }
        "setup" => {
            let server = match flag_val(args, "server") {
                Some(s) => s,
                None => match prompt("Orbit server URL (https://...)") {
                    Ok(s) => s,
                    Err(e) => {
                        eprintln!("torbit-bridge: {e}");
                        return 1;
                    }
                },
            };
            let workspace = match flag_val(args, "workspace") {
                Some(w) => w,
                None => match prompt("Workspace id") {
                    Ok(w) => w,
                    Err(e) => {
                        eprintln!("torbit-bridge: {e}");
                        return 1;
                    }
                },
            };
            let cred = match resolve_credential(args) {
                Ok(c) => c,
                Err(e) => {
                    eprintln!("torbit-bridge: {e}");
                    return 1;
                }
            };
            let keys = match FileKeyStore::open_default() {
                Ok(k) => k,
                Err(e) => {
                    eprintln!("torbit-bridge: {e}");
                    return 1;
                }
            };
            let force = has_flag(args, "force");
            let name = flag_val(args, "name");
            match enroll(&http, &keys, &server, &workspace, name.as_deref(), &cred, force).await {
                Ok(cfg) => {
                    println!("Enrolled. Device {} delivers to {} (key: {}).", cfg.device_id, cfg.address, cfg.key_provider);
                    0
                }
                Err(e) => {
                    eprintln!("torbit-bridge: {e}");
                    1
                }
            }
        }
        "revoke" => {
            let local_only = has_flag(args, "local-only");
            let cred = if local_only {
                None
            } else {
                match resolve_credential(args) {
                    Ok(c) => Some(c),
                    Err(e) => {
                        eprintln!("torbit-bridge: {e}");
                        return 1;
                    }
                }
            };
            let keys = match FileKeyStore::open_default() {
                Ok(k) => k,
                Err(e) => {
                    eprintln!("torbit-bridge: {e}");
                    return 1;
                }
            };
            match revoke(&http, &keys, cred.as_ref(), local_only).await {
                Ok(()) => {
                    println!("Device revoked. Local key, config, and state removed.");
                    0
                }
                Err(e) => {
                    eprintln!("torbit-bridge: {e}");
                    1
                }
            }
        }
        "run" => {
            let interval_secs = flag_val(args, "interval")
                .and_then(|s| s.parse::<u64>().ok())
                .unwrap_or(60)
                .max(5);
            let once = has_flag(args, "once");
            let cfg = match read_config() {
                Ok(Some(c)) => c,
                Ok(None) => {
                    eprintln!("torbit-bridge: {NOT_ENROLLED}");
                    return 1;
                }
                Err(e) => {
                    eprintln!("torbit-bridge: {e}");
                    return 1;
                }
            };
            let signer = match FileKeyStore::open_default().and_then(|ks| ks.open(&cfg.key_name)) {
                Ok(s) => s,
                Err(e) => {
                    eprintln!("torbit-bridge: {e}");
                    return 1;
                }
            };
            let adapter = match McpOutlookAdapter::connect(Duration::from_secs(120)) {
                Ok(a) => a,
                Err(e) => {
                    eprintln!("torbit-bridge: {e}");
                    return 1;
                }
            };
            let mut engine = Engine::new(http, cfg, signer, adapter);
            if once {
                match engine.run_once().await {
                    Ok(r) => {
                        println!("seen {}, delivered {}, skipped {}, pending {}", r.seen, r.delivered, r.skipped, r.pending);
                        engine.close().await;
                        return 0;
                    }
                    Err(e) => {
                        eprintln!("torbit-bridge: {e}");
                        engine.close().await;
                        return 1;
                    }
                }
            }
            loop {
                match engine.run_once().await {
                    Ok(r) => println!("sweep: seen {}, delivered {}, skipped {}, pending {}", r.seen, r.delivered, r.skipped, r.pending),
                    Err(e) => logf(&format!("sweep failed: {e}")),
                }
                tokio::select! {
                    _ = sleep(Duration::from_secs(interval_secs)) => {}
                    _ = tokio::signal::ctrl_c() => {
                        engine.close().await;
                        return 0;
                    }
                }
            }
        }
        "upgrade" => {
            let opts = UpgradeOptions {
                check: has_flag(args, "check"),
                version: flag_val(args, "version"),
                repo: flag_val(args, "repo"),
            };
            match run_upgrade(&http, &opts).await {
                Ok(UpgradeOutcome::Checked(UpdateCheckOutcome::UpToDate { current, tag, .. })) => {
                    println!("torbit-bridge {current} is up to date ({tag}).");
                    0
                }
                Ok(UpgradeOutcome::Checked(UpdateCheckOutcome::UpdateAvailable { current, release })) => {
                    println!(
                        "Update available: {current} -> {} ({})",
                        release.version, release.tag_name
                    );
                    if !release.html_url.is_empty() {
                        println!("Release: {}", release.html_url);
                    }
                    0
                }
                Ok(UpgradeOutcome::Checked(UpdateCheckOutcome::OlderTarget { current, release })) => {
                    println!(
                        "Target release {} ({}) is older than current {current}.",
                        release.version, release.tag_name
                    );
                    0
                }
                Ok(UpgradeOutcome::AlreadyOnVersion { version }) => {
                    println!("torbit-bridge {version} is already up to date.");
                    0
                }
                Ok(UpgradeOutcome::Upgraded { from, to, tag, updated_paths }) => {
                    println!("Upgraded torbit-bridge from {from} to {to} ({tag}).");
                    for p in updated_paths {
                        println!("Updated: {}", p.display());
                    }
                    0
                }
                Err(e) => {
                    eprintln!("torbit-bridge: {e}");
                    1
                }
            }
        }
        "backfill" => {
            let Some(since_str) = flag_val(args, "since") else {
                eprintln!("torbit-bridge: backfill requires --since <RFC3339 timestamp>");
                return 2;
            };
            let Ok(since_dt) = DateTime::parse_from_rfc3339(&since_str) else {
                eprintln!("torbit-bridge: invalid --since timestamp");
                return 2;
            };
            let cfg = match read_config() {
                Ok(Some(c)) => c,
                Ok(None) => {
                    eprintln!("torbit-bridge: {NOT_ENROLLED}");
                    return 1;
                }
                Err(e) => {
                    eprintln!("torbit-bridge: {e}");
                    return 1;
                }
            };
            let signer = match FileKeyStore::open_default().and_then(|ks| ks.open(&cfg.key_name)) {
                Ok(s) => s,
                Err(e) => {
                    eprintln!("torbit-bridge: {e}");
                    return 1;
                }
            };
            let adapter = match McpOutlookAdapter::connect(Duration::from_secs(120)) {
                Ok(a) => a,
                Err(e) => {
                    eprintln!("torbit-bridge: {e}");
                    return 1;
                }
            };
            let mut engine = Engine::new(http, cfg, signer, adapter);
            let res = engine.backfill(since_dt.with_timezone(&Utc)).await;
            engine.close().await;
            match res {
                Ok(r) => {
                    println!("backfill: seen {}, delivered {}, skipped {}, pending {}", r.seen, r.delivered, r.skipped, r.pending);
                    0
                }
                Err(e) => {
                    eprintln!("torbit-bridge: {e}");
                    1
                }
            }
        }
        _ => {
            eprintln!("torbit-bridge: unknown command \"{cmd}\"");
            usage();
            2
        }
    }
}
