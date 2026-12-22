# Changelog

> **Note:** `0.4.1+7` was never used — a patch-numbering collision with a parallel branch bumped `0.4.1+6` straight to `0.4.1+8` (`69afdc5`). `0.4.1+8` and `0.4.1+10` shipped straight to `main` without a git tag. Releases before the rename to `torbit` (`0.3.0+1`–`0.4.1+2`) carry legacy `worbit-v*` tags; see [Upgrade and rollback](docs/guides/upgrade.md).

## 0.6.0+7

**Windows installer.** `torbit-setup-windows-x86_64-<version>.exe` (NSIS) replaces `windows/install.ps1` and `uninstall.ps1` for fresh installs, upgrades, and uninstall (PR #68). It writes `torbit.env` from a wizard or `/CONFIG=`, generates the app key, applies the folder ACLs, checks the config, and registers the service. Upgrades keep the install and data folders, config, app key, service name and logon account, refuse downgrades without `/ALLOWDOWNGRADE`, and roll back to `orbit.exe.previous` if the config check or service start fails. Silent mode (`/S`) exits non-zero on any failure and writes messages to `%TEMP%\torbit-setup.log`. Uninstall keeps the data folder unless `/REMOVEDATA` is passed. Installs made with `install.ps1` or under the old `Worbit` folders are detected by their folder layout and upgraded in place; this path has not been run against a real older install yet, so try it on a staging server first. See [Upgrade and rollback](docs/guides/upgrade.md).

**Outlook bridge.**

- `torbit-bridge upgrade` now compares the `+N` build number, so bridge-only releases such as this one are offered; it no longer downgrades a newer local build (PR #67).
- A non-revoked 401 (for example a skewed clock) stops the sweep instead of skipping every message for good; mail is retried on the next sweep (PR #67).
- `torbit-bridge run` reconnects when `msoutlook-mcp` dies, and retries after a timeout use a fresh connection (PR #67).
- `state.json` and `config.json` are written atomically and survive concurrent readers on Windows (PRs #67, #70); the sweep lock is now an OS file lock that is released when a process exits (PR #73).
- Messages with undecodable attachments or unparseable received times are no longer dropped silently, one unreadable message no longer blocks the cursor, and CR/LF in MIME types, Content-IDs and sender addresses is rejected (PR #67).

**Release and CI.** Actions are pinned to commit SHAs, the release publishes from a separate job that alone has write access, and releases run the same gates as pull requests (PR #66). `bootstrap.ps1` checks that the upstream tag still resolves to the commit in `upstream.lock`. Upstream server test packages that fail intermittently on the Windows runner are rerun once on their own (PR #69).

**Docs.** CHANGELOG reordered and backfilled, `AGENTS.md` added, agent wiki refreshed (PR #65).

**Patches.** 0006 and 0009 are re-exported under the maintainer's identity; their content is unchanged (PR #72).

## 0.6.0+6

- Include single-occurrence words in poll tallies: lower the `words` threshold from count ≥ 2 to count ≥ 1 so small cohorts don't get an empty word cloud; raw answers stay excluded (patch 0009, issue #62, PR #63).

## 0.6.0+5

- Reuse one `msoutlook-mcp` client in the desktop UI for health probes and sweeps instead of spawning it per call; it reconnects when the process dies or a call fails and resets on unenroll (PR #57).
- Bound sweep delivery concurrency to 4 workers and batch `state.json`/`bridge.log` writes per sweep instead of per item; serialize `mcpClient.call` because the stdio JSON-RPC stream is single-flight (PR #59).
- Start `torbit-bridge` hidden in the tray (`Hidden` + `SkipTaskbar`, no Dock icon on macOS) and show it only from the tray or a second launch; redesign the native UI with a sidebar, status hero, and grouped diagnostics (PR #60).

## 0.6.0+4

- Add a persistent presenter participant link, a Bearer-token + scoped-CORS tally route, and aggregated `words` tallies for free-text poll questions (patch 0009 amendment, issue #54, PR #55).

## 0.6.0+3

- Add patch `0009`: public token poll mode for form views (issue #52). A teamspace database form can be opened as a capability-link poll — no account needed, votes stored under a sentinel "Poll respondent (no account)" user, one vote per voter (client UUIDv7, hashed server-side), 30 votes/hour per voter, presenter tally shows counts only. Undocumented routes, no OpenAPI or migration changes.

## 0.6.0+2

- Rebuild `torbit-bridge` in Go with [mygo](https://github.com/egoist/mygo) native UI and tray, replacing Rust + Rune. Every command, the sweep engine, `msoutlook-mcp` stdio client, enrollment, `torbit-bridge-v1` signing, install/auto-start, upgrades and diagnostics are ported. `config.json`, `state.json`, keys and their locations stay compatible, so enrolled PCs upgrade in place.
- Drop Rust from the bridge: remove `Cargo.toml`, `Cargo.lock`, `src/` and `rust-toolchain.toml`; `.mise.toml` pins Go `1.27.3`. Bridge CI runs `go vet`/`go test`/`go build` on macOS and Windows and still requires `--list-scenes` to exit 2.
- `scripts/build-bridge.ps1` cross-compiles the bridge with Go (`CGO_ENABLED=0`, `-trimpath`) and stamps `main.Version` from `VERSION` without the overlay suffix.
- Stop `torbit-bridge --list-scenes` and other agent-tooling flags from opening the desktop UI in a release build: `main` refuses them with exit 2. This is the hang that stalled Windows CI for 47 minutes (issue #49).

## 0.6.0+1

- Rebase onto upstream Orbit `v0.6.0`, which rewrote the server in Go. `orbit.exe` is now built with Go `1.27.3` without CGO; Rust is only needed for `torbit-bridge`.
- Rewrite the server patches in Go and renumber the series to `0001`-`0008`.
- Drop the outbound proxy patch: Go reads `HTTPS_PROXY`, `HTTP_PROXY` and `NO_PROXY` itself.
- Add Windows portability fixes and Windows DNS server discovery (patch 0001).
- Manual GitHub App registration accepts optional `client_id` and `client_secret` (patch 0003).
- Bridge device enrollment, listing and revocation accept a session cookie or a personal API token (patch 0004).
- Build `torbit-bridge` on Windows CI with Rust `1.98.1`; `1.97.1` could not compile it.

## 0.5.1+2

- Replace the TypeScript/Bun Outlook bridge (`bridge/`) with a unified Rust application in `packages/torbit-bridge/` built with `tokio`, `reqwest`, `p256`, and Rune (`rune-kit` + `rune-theme-opencode`).
- Migrate `torbit-bridge` to the new `msoutlook-mcp` (`v0.3+`) stdio JSON-RPC server and Microsoft Graph API message format.
- Add interactive UI enrollment, management, system tray / menu bar support, XDG config/data paths, and cross-platform `~/.local/share/bin` install/uninstall with auto-start registration.
- Update `scripts/build-bridge.ps1`, `scripts/package.ps1`, `scripts/check-docs.ts`, and GitHub Actions workflows for `packages/torbit-bridge/`.

## 0.5.1+1

- Rebase onto upstream Orbit `v0.5.1`.
- Fix release build: qualify `GitHubHost` in `HttpPlatformLayer::with_github_host` (patch 0002).

## 0.5.0+1

- Rebase the patch series onto upstream Orbit `v0.5.0`.
- Drop the chat GIF search and picker patch (`0010-feat-chat-gif-picker.patch`).

## 0.4.1+13

- Allow client-side GIF search under Content Security Policy by adding
  `connect-src 'self' https:` to security headers, permitting the browser to
  query Tenor, Giphy, and custom providers without violating `default-src 'self'`
  (patch 0010).

## 0.4.1+12

- Switch Tenor GIF search in the chat composer to the official client browser
  key, send GIFs as interactive Tenor embeds in chat messages, isolate the
  pinned category header to eliminate pill overlap, and render GIFs in an
  uncropped 2-column masonry layout preserving natural aspect ratios (PR #33).

## 0.4.1+11

- Add GIF search and a picker popover to the chat composer toolbar (patch 0010,
  ticket #30, PR #32). Users can search, preview, and send animated GIFs
  directly in chat channels and direct messages, powered by configurable GIF
  providers (Tenor, Giphy, or custom/self-hosted endpoints).

## 0.4.1+10

- Fix email body framing under Content Security Policy: add `'self'` to the
  top-level `frame-src` directive so the web reading pane is permitted to frame
  the sandboxed `/api/v1/mail/content/{token}` endpoint (patch 0008).
- Run the Outlook bridge logon task silently in the background with no console
  window (`--windows-hide-console`, `Hidden: true`).

## 0.4.1+9

- Fix the HTML message body in the web reading pane: the sandboxed iframe
  showed a broken document because the server sent
  `Cross-Origin-Opener-Policy: same-origin` on the view document, which
  forbids a nested browsing context from loading a response (patch 0008).
  The framed document now gets `unsafe-none`; every other response still
  isolates its opener.

## 0.4.1+8

- Draw the Mermaid diagrams of the web app (code blocks in tasks, comments,
  chat and the docs pages) with [Pele](https://pele.run) instead of
  Mermaid.js: the same Mermaid syntax at about a tenth of the bundle
  (230 kB against 1.6 MB gzip) and no dependencies (patch 0009). Diagram
  colours now follow the app theme through CSS variables, so light and dark
  need no separate render, and a failed drawing names the problem instead of
  Mermaid's "Expecting" lists. The `mermaid` code fence and the diagram
  types are unchanged.

## 0.4.1+6

- Replace the bridge's own PowerShell/COM Outlook helper with a client for the
  local [`msoutlook-mcp`](https://github.com/t128n/msoutlook-mcp) daemon (MCP
  Streamable HTTP). The bridge now makes one `read_mail` call per item for the
  body, transport headers, Content-ID/MIME type and attachment bytes, and drains
  `list_mail` cursor pages oldest-first. The PC has one Outlook automation stack
  instead of two, and agent clients and the bridge read the same session.
- **New runtime dependency:** `msoutlook-mcp` 0.2.0 or later must be installed,
  its daemon running and its logon task enabled. `setup` verifies it before
  enrolling, `install` ensures/starts its task, `doctor` checks it (health,
  token, state, version floor, task), and `upgrade` warns but never upgrades it.
  `uninstall` removes only the bridge's task. `setup` now has a dependency step.
- Missing, stopped or too-old `msoutlook-mcp` fails `doctor` with the fix; a
  daemon in its `error` state or a 401 fails the sweep instead of silently
  skipping mail. A skipped attachment (`too_large`/`total_cap`/`unavailable`)
  records the whole item as 413.
- Wire format, enrollment, CNG key, state and `torbit-bridge-v1` are unchanged;
  an enrolled PC needs no re-enrollment, but must install the dependency first.
  `docs/bridge.md`, `docs/deploy-windows.md`, `README.md` and `bridge/README.md`
  describe the dependency, the second logon task and offline mirroring.

## 0.4.1+5

- Rewrite the Outlook bridge in TypeScript (`bridge/`), compiled with Bun into one
  `torbit-bridge.exe`, replacing `bridge.ps1` and `TorbitBridge.psm1`. Commands:
  `setup` (guided enroll + Outlook check + logon task), `doctor`, `install`,
  `uninstall`, `upgrade` (checksum-verified self-update from the release), `run`,
  `backfill`, `status`, `revoke`, `start`, `stop`, `logs`. `install` copies the exe to
  `%LOCALAPPDATA%\Torbit\Bridge\bin` and registers a per-user Task Scheduler logon
  task ("Torbit Bridge") that runs in the signed-in user's own session, where classic
  Outlook works; no administrator rights, no UAC prompt, no Windows service.
  It keeps the same `config.json`, `state.json`, CNG key and wire format, so enrolled PCs
  need no re-enrollment. Outlook is driven through a hidden Windows PowerShell helper, so
  the exe is about 110 MB (it carries the Bun runtime). `enroll` is now `setup`
  (`setup --force` enrolls again). PCs that ran the short-lived Go service bridge: remove the old
  service once with `sc.exe stop TorbitBridge & sc.exe delete TorbitBridge` (`doctor` says so).
- **Breaking:** the bridge uses `torbit-bridge-v1` and `X-Torbit-*` (patch 0006, the
  Go bridge, vectors and docs); no `worbit` names remain in the bridge. Upgrade the
  server and all bridge PCs together; an old bridge gets 401 until upgraded. Devices
  need no re-enrollment, but a bridge folder under `%LOCALAPPDATA%\Worbit\Bridge`
  or `WORBIT_BRIDGE_HOME` is no longer read: move it to `%LOCALAPPDATA%\Torbit\Bridge`.
- The bridge sweeps every 60 seconds instead of listening for Outlook's new-mail
  event, and follows `HTTPS_PROXY` or the manual Windows proxy (no PAC scripts).
- Releases carry `torbit-bridge-windows-x86_64-<version>.exe` and its checksum in
  `SHA256SUMS`; `scripts/build-bridge.ps1` builds it, and CI tests and smoke-tests it on Windows.

## 0.4.1+4

- Rewrite the Outlook bridge in Go as `torbit-bridge.exe`, replacing `bridge.ps1`/
  `TorbitBridge.psm1`, with a native Windows Service worker and `setup`, `doctor`,
  `install`, `uninstall`, `upgrade`, `enroll`, `revoke`, `status`, `run`, `backfill`,
  `start`, `stop`, `logs` and `version` commands. Config, state, CNG key names and
  the wire format are unchanged. (Superseded by the TypeScript/Bun rewrite in
  `0.4.1+5`.)
- Rename the bridge wire format from `worbit-bridge-v1` to `torbit-bridge-v1` and
  `X-Torbit-*` headers; old bridges and the new server reject each other, but
  enrollment is unaffected.
- Remove the remaining `worbit` names from the bridge: drop the `WORBIT_BRIDGE_HOME`/
  `Worbit\Bridge` fallbacks and the legacy "Worbit Bridge" task cleanup.

## 0.4.1+3

- Rename the project from worbit to torbit ("Torben's Orbit"). Release artifacts are
  now `torbit-windows-x86_64-<version>.zip`, the tag prefix is `torbit-v`, and the
  Outlook bridge module is `TorbitBridge.psm1`. Existing installs keep working:
  see `docs/upgrade.md`.
- Rename the unmanaged `worbit_github_host_binding` table to
  `torbit_github_host_binding`. Patch 0002 renames an existing table in one
  transaction at startup, keeping the row and the immutable host binding, and
  creates the new table on fresh databases. Take a backup first: a worbit build
  does not find the renamed table.
- `install.ps1` keeps an existing `Worbit` install and data folder, moves
  `worbit.env` to `torbit.env`, and uses `torbit.env.example` for new installs.
- Add patch 0007: a dismissible notice in the web app that torbit is an unofficial
  fork not affiliated with coollabsio, with links to upstream Orbit and this repo.
- Keep attribution to coollabsio/orbit in README and NOTICE.

## 0.4.1+2

- Add the Outlook bridge: signed, per-user inbound mail intake that needs no DNS
  or MX control (patches 0005 and 0006). Devices enroll with an ECDSA P-256 key,
  and deliveries are verified, replay-protected and stored through the stock
  intake pipeline. The feature is off unless `ORBIT_MAIL_BRIDGE_REGISTRY_PATH`
  is set, and it adds no database schema change.
- Add the PowerShell bridge (`bridge/`) with enroll, run, backfill, status,
  revoke and logon autostart, plus `docs/bridge.md` and `docs/bridge-signing.md`
  with shared test vectors.
- Package the Outlook bridge (`bridge/`) and its docs (`docs/bridge.md`,
  `docs/bridge-signing.md`) in the release zip.
- `install.ps1` reads the opt-in `ORBIT_MAIL_BRIDGE_REGISTRY_PATH`, creates its
  directory and applies the data-directory ACL. The feature stays off unless
  the setting is present in `worbit.env`.
- Add `tests/packaging.tests.ps1`.

## 0.4.1+1

- Rebase the patch series onto upstream Orbit `v0.4.1`. Resolve conflicts in the
  GitHub host patch (`integration_routes.rs`, `config.rs`, deploy compose and
  operations docs) and update the proxy test for the new `issuer` field.
- Keep Windows path separators in the write-lock call-site tag, so the upstream
  `write_lock` unit test passes on Windows (patch 0001).

## 0.3.0+6

- Version bump only; no functional change (`37367b5`).

## 0.3.0+5

- Add the manual GitHub App registration endpoint
  (`POST /api/v1/workspaces/{workspace_id}/github/manual-registration`) for
  GitHub Enterprise and personal-account setups where the manifest flow is
  unavailable.

## 0.3.0+4

- Add outbound system proxy support (`#2`). Dropped at the `v0.5.1` rebase
  once Go's default transport read the proxy variables itself; see `0.6.0+1`.

## 0.3.0+3

- Create the app key during install when `ORBIT_APP_KEY_FILE` is missing, using
  APIs available in the built-in Windows PowerShell 5.1. The key file is
  restricted to SYSTEM, Administrators, and the service account.
- Add `ORBIT_APP_KEY_FILE` to the env file when neither that setting nor
  `ORBIT_APP_KEY` is present.
- Document trying Orbit in development mode before installing the service,
  including console/log behaviour and the loopback restriction.
- Run the native service install test under Windows PowerShell 5.1.

## 0.3.0+2

- Add configurable GitHub Enterprise hosts (`ORBIT_GITHUB_URL`) for GHES and
  GHEC with data residency.
- Derive REST, GraphQL, OAuth, App manifest, installation, issue and pull URLs
  from the configured host.
- Thread the host through sign-in, 2FA, integrations, link previews, CSP and
  task links.
- Bind the database to the first GitHub host. The binding lives in an unmanaged
  `worbit_github_host_binding` table, so the main Orbit schema version stays
  stock `0092`.
- Drop polling entirely. GHE deployments use inbound webhooks.

## 0.3.0+1

Initial scaffold.

- Standalone build repo pinned to Orbit `v0.3.0`.
- Native Windows Service patch (`0001`): SCM install/uninstall, service-name and
  env-file arguments, `ORBIT_LOG_FILE`, Windows backup rename fixes.
- PowerShell bootstrap/verify/apply/build/package scripts.
- Windows install/uninstall helpers with ACLs and a recorded env file.
- CI: Windows build, binary smoke test, native service install/start/stop test,
  patch verification against upstream tags, release packaging.
