//! Whether Rune's agent-tooling flags (`--list-scenes`, `--snap`, `--tree`, ...) exist in this
//! build, and what to do when they do not.
//!
//! Rune compiles its tooling into debug builds and into release builds only with the `tooling`
//! feature. In any other build `Args::parse_process_argv` parses *no* process flags and leaves
//! every argument to the app. Unchecked, `torbit-bridge --list-scenes` then falls through
//! `main` into `ui::run_ui()`, starts the window and never exits on a headless machine: that
//! hung Windows CI run 48029084099 for 47 minutes (issue #49). Refuse them fast instead.
//!
//! `rune::tooling::flags()` is empty exactly when the tooling is missing, so the names cannot be
//! asked for at run time in a release build. They are listed here instead, and
//! `every_rune_tooling_flag_is_listed` fails when a Rune revision adds one.

/// Mirrors Rune's `dev_tooling_enabled`: `true` in debug builds, or in a release build that
/// enables this crate's `tooling` feature (which turns on `rune/tooling`).
pub const AVAILABLE: bool = cfg!(any(debug_assertions, feature = "tooling"));

/// Rune's tooling flag names (`crates/rune/src/tooling/flags.rs` at the pinned revision).
pub const RUNE_TOOLING_FLAGS: &[&str] = &[
    "--at",
    "--chrome",
    "--clip-out",
    "--cols",
    "--cpu-boot",
    "--cpu-boot-threads",
    "--crop",
    "--desktop",
    "--duration",
    "--every",
    "--first-pixels",
    "--fps",
    "--frames",
    "--font-smoothing",
    "--help",
    "--hot",
    "--hot-control",
    "--html",
    "--html-template",
    "--html-widths",
    "--json",
    "--keys",
    "--keys-theme",
    "--list-scenes",
    "--list-stories",
    "--list-windows",
    "--max-duration",
    "--native",
    "--out",
    "--playground",
    "--pointer",
    "--realtime",
    "--scale",
    "--scene",
    "--script",
    "--scroll-bars",
    "--seekable",
    "--settle",
    "--size",
    "--snap",
    "--snap-on-patch",
    "--stage-only",
    "--start",
    "--strip",
    "--theme",
    "--trace",
    "--trace-all",
    "--tree",
    "--tree-at",
    "--until-idle",
    "--variant",
    "--video",
    "--video-fps",
    "--whole-window",
    "--window",
    "--window-script",
];

/// The Rune tooling flag `arg` names, when this build has no such flags. Accepts `--flag` and
/// `--flag=value`.
pub fn refused(arg: &str) -> Option<&'static str> {
    refused_with(arg, AVAILABLE)
}

fn refused_with(arg: &str, tooling_available: bool) -> Option<&'static str> {
    if tooling_available {
        return None;
    }
    let name = arg.split('=').next().unwrap_or(arg);
    RUNE_TOOLING_FLAGS.iter().copied().find(|flag| *flag == name)
}

/// What `main` prints before exiting 2 when it refuses a tooling flag.
pub fn refusal_message(flag: &str) -> String {
    format!(
        "torbit-bridge: {flag} is Rune agent tooling, and this build has none\n\
         \x20 a debug build always has it; a release build gets it with  cargo build --release --features tooling\n\
         \x20 run `torbit-bridge help` for the bridge commands"
    )
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn every_rune_tooling_flag_is_listed() {
        // Debug builds (and release builds with the `tooling` feature) see Rune's full table;
        // a Rune bump that adds a flag fails here, not as a hang in CI. Release tests without
        // the feature get an empty table from Rune, so the macOS `bridge` job's debug tests are
        // the drift gate; the release guard itself is exercised by the Windows binary probe.
        if !AVAILABLE {
            return;
        }
        let flags = rune::tooling::flags();
        assert!(flags.len() > 20, "Rune's flag table should be visible in this build");
        for flag in flags {
            assert!(
                RUNE_TOOLING_FLAGS.contains(&flag.name),
                "add {} to RUNE_TOOLING_FLAGS",
                flag.name
            );
            assert_eq!(refused_with(flag.name, false), Some(flag.name));
            assert_eq!(refused_with(&format!("{}=1", flag.name), false), Some(flag.name));
        }
    }

    #[test]
    fn release_builds_leave_bridge_commands_and_arguments_alone() {
        for arg in ["setup", "run", "--server", "--device", "-x", "inbox@example.com", ""] {
            assert_eq!(refused_with(arg, false), None, "{arg} is not Rune tooling");
        }
    }

    #[test]
    fn tooling_builds_parse_their_own_flags() {
        assert_eq!(refused_with("--list-scenes", true), None);
    }

    #[test]
    fn list_scenes_is_covered() {
        assert_eq!(refused_with("--list-scenes", false), Some("--list-scenes"));
        assert!(refusal_message("--list-scenes").contains("--list-scenes"));
    }
}
