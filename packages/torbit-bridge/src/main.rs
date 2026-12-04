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
mod ui;
mod upgrade;

use std::env;
use std::process;

fn main() {
    let args: Vec<String> = env::args().skip(1).collect();
    if cli::is_cli_command(args.first().map(|s| s.as_str())) {
        process::exit(cli::run_cli(&args));
    }
    ui::run_ui();
}
