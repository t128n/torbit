//! Torbit Mail Bridge — unified Rust CLI + Rune desktop UI.

#![forbid(unsafe_code)]

mod cli;
mod doctor;
mod enroll;
mod http;
mod install;
mod mcp;
mod mime;
mod sign;
mod state;
mod sweep;
mod tooling;
mod ui;
mod upgrade;

use std::env;
use std::process;

fn main() {
    let args: Vec<String> = env::args().skip(1).collect();
    if cli::is_cli_command(args.first().map(|s| s.as_str())) {
        process::exit(cli::run_cli(&args));
    }
    // A release build without Rune's tooling parses no Rune flags, so `--list-scenes` and
    // friends would silently start the UI instead of failing. Exit 2 like Rune's own headless
    // startup failure, so CI and scripts see an error rather than a window that never closes.
    if let Some(flag) = args.iter().find_map(|arg| tooling::refused(arg)) {
        eprintln!("{}", tooling::refusal_message(flag));
        process::exit(2);
    }
    ui::run_ui();
}
