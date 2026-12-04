# Tooling and CI

- **2026-12-04 (`t128n/torbit@b6bd19a`):** Documentation was restructured into `docs/quick-starts/`, `docs/learn/`, `docs/guides/`, and `docs/reference/`, with [scripts/check-docs.ts](../../../scripts/check-docs.ts) added to CI.
- **2026-12-04 (post-`789b6df`):** Fixed [scripts/package.ps1](../../../scripts/package.ps1) and [tests/packaging.tests.ps1](../../../tests/packaging.tests.ps1), which still referenced `bridge/dist` and flat `docs/*.md` paths from before `b6bd19a` and `789b6df`. Both are Windows PowerShell scripts and are verified on Windows CI rather than macOS.
- **2026-12-04 (post-`789b6df`):** Added a reverse CLI check to [scripts/check-docs.ts](../../../scripts/check-docs.ts) so any `### <cmd>` in [Bridge CLI reference](../../reference/bridge-cli.md) missing from `packages/torbit-bridge/src/cli.rs` (`is_cli_command`) fails the docs check.
- **2026-12-04 (post-`789b6df`):** Added `.github/workflows/upstream-watch.yml` (daily at `07:00 UTC` + `workflow_dispatch`) to compare `coollabsio/orbit` latest release against [upstream.lock](../../../upstream.lock) and open/update a deduplicated GitHub Issue when a newer release exists.
- **2026-12-04 — Local Rust toolchain:** `parlance@0.1.2` (a dependency of `packages/torbit-bridge`) requires `rustc >= 1.96`. On macOS, the default `rustc` (`1.95.0`) failed to build `parlance@0.1.2`, while `cargo +stable` (`1.98.1`) succeeded. The user noted `mise` can be used for Rust locally; Windows CI pins `1.97.1` in `.github/workflows/build.yml`.

Related: [Decisions](decisions.md), [Torbit Bridge](torbit-bridge.md).
