# Torbit Bridge

- **2026-12-04 (`t128n/torbit@789b6df`):** The Outlook bridge was rebuilt in Rust + Rune under `packages/torbit-bridge/`, replacing the earlier TypeScript/Bun `bridge/` CLI, and migrated to `msoutlook-mcp` `v0.3+` stdio JSON-RPC and Microsoft Graph message payloads.
- **2026-12-04 (`t128n/torbit@789b6df`):** `packages/torbit-bridge/src/install.rs` supports cross-platform installation: Windows Task Scheduler (`Torbit Bridge`), macOS LaunchAgents (`~/Library/LaunchAgents/dev.torbit.bridge.plist`), and Linux XDG autostart (`~/.config/autostart/torbit-bridge.desktop`).
- **2026-12-04 (post-`789b6df`):** Added `packages/torbit-bridge/src/upgrade.rs` and `Http::download_bytes` in `packages/torbit-bridge/src/http.rs` to query GitHub releases (`t128n/torbit`), verify `SHA256SUMS`, and perform Windows executable self-replacement. Wired `upgrade` into `cli.rs` and added an async "Software update" check/upgrade row to `ui.rs`.
- **2026-12-04 (post-`789b6df`):** Expanded `packages/torbit-bridge` unit tests from `sign.rs`, `mime.rs`, and `ui.rs` to also cover `upgrade.rs`, `mcp.rs`, `sweep.rs`, `enroll.rs`, and `state.rs` (30 tests passing under `cargo +stable test --locked` on macOS). Windows-only self-replace in `run_upgrade` remains unexecuted on macOS.

Related: [Decisions](decisions.md), [Tooling and CI](tooling-and-ci.md).
