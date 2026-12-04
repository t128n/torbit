# Decisions

- **2026-12-04 — Agent wiki location:** Agreed with the user to store the shared agent wiki under `docs/agents/wiki/`.
- **2026-12-04 — Chat GIF picker dropped permanently:** Confirmed with the user that `0010-feat-chat-gif-picker.patch` (dropped during the `v0.5.0+1` rebase in `t128n/torbit@da8eeb5`) is out of scope and will not be re-ported.
- **2026-12-04 — Upstream patch tracking & release notifications:** Confirmed with the user that upstream PRs `#81` (Windows native service, `0001`) and `#82` (GitHub Enterprise host, `0002`) had not landed in `coollabsio/orbit` as of `2026-12-04`. Added `.github/workflows/upstream-watch.yml` to check `coollabsio/orbit` releases daily against [upstream.lock](../../../upstream.lock) and open or update a deduplicated GitHub Issue when a newer upstream release is published.
- **2026-12-04 — `torbit-bridge upgrade` in CLI and UI:** Decided to re-implement `upgrade` in the Rust bridge (`packages/torbit-bridge/`) for both the CLI (`--check`, `--version`, `--repo`) and the Rune desktop UI, rather than removing it from [Bridge CLI reference](../../reference/bridge-cli.md) and [scripts/package.ps1](../../../scripts/package.ps1).

Related: [Torbit Bridge](torbit-bridge.md), [Tooling and CI](tooling-and-ci.md).
