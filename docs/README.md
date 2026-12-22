# torbit documentation

Navigation follows the `perfect-docs` layout: **Quick starts** for each mode of use, **Learn** for concepts in dependency order, **Guides** for specific tasks, and **Reference** for every command, script parameter, configuration setting, and wire contract.

See [GLOSSARY.md](../GLOSSARY.md) for canonical terms.

## Quick starts

- [Server operator quick start](quick-starts/server.md) — install and run `orbit.exe` as a native Windows Service.
- [Outlook bridge quick start](quick-starts/bridge.md) — enroll a Windows PC and deliver Outlook mail to Orbit.
- [Overlay maintainer quick start](quick-starts/maintainer.md) — bootstrap, verify patches, and build `torbit` from source.

## Learn

- [Learn torbit](learn/index.md) — problems `torbit` solves and core concepts in learning-graph order.

## Guides

- [Deploy torbit on Windows Server](guides/deploy-windows.md) — reverse proxy, ACLs, offline installs, and verification.
- [Configure GitHub Enterprise](guides/github-enterprise.md) — GHES, GHEC with data residency, and manual GitHub App registration.
- [Upgrade and rollback](guides/upgrade.md) — upgrade safely (including from `worbit`) and roll back with backups.
- [Maintain the patch series](guides/patches.md) — rebase onto a new upstream tag and keep the series small.

## Reference

- [Bridge CLI](reference/bridge-cli.md) — every `torbit-bridge` command, flag, and environment variable.
- [PowerShell scripts](reference/scripts.md) — parameters for `windows/*.ps1` and `scripts/*.ps1`.
- [Configuration](reference/config.md) — `torbit`-specific `ORBIT_*` settings and `upstream.lock`.
- [Bridge wire format (`torbit-bridge-v1`)](reference/bridge-signing.md) — HTTP headers, signed string, verification order, and test vectors.
- [Release checksum signing](reference/release-signing.md) — Ed25519 key, `SHA256SUMS.sig` format, CI signing, and the bridge's embedded trust list.
