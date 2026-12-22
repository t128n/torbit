# torbit

> **torbit is Torben's unofficial fork of Orbit and is not affiliated with or supported by
> coollabsio.** Orbit is Copyright coollabsio and Orbit contributors and is licensed under the Apache
> License, Version 2.0. Upstream: <https://github.com/coollabsio/orbit>. This project:
> <https://github.com/t128n/torbit>. Formerly called `worbit` ("Windows Orbit"); see [Upgrade and rollback](docs/guides/upgrade.md).

Reproducible Windows builds of [Orbit](https://github.com/coollabsio/orbit) with:

- a **native Windows Service** (`orbit service install`), no WinSW or NSSM;
- **GitHub Enterprise** host support (GHES and GHEC with data residency);
- an optional **Outlook bridge** (`torbit-bridge.exe`) that delivers a user's Outlook mail through [`msoutlook-mcp`](https://github.com/t128n/msoutlook-mcp).

Orbit's server is written in Go; the Outlook bridge is a Go desktop app built with [mygo](https://github.com/egoist/mygo).

`torbit` pins one upstream release tag in [`upstream.lock`](upstream.lock), applies an ordered patch series from [`patches/series`](patches/series), and publishes a Windows binary plus install scripts. Upstream source is never vendored in this repository.

## Documentation

Start with the [documentation index](docs/README.md) and [GLOSSARY.md](GLOSSARY.md):

- **Quick starts:** [Server operator](docs/quick-starts/server.md) · [Outlook bridge](docs/quick-starts/bridge.md) · [Overlay maintainer](docs/quick-starts/maintainer.md)
- **Learn:** [Learn torbit](docs/learn/index.md)
- **Guides:** [Deploy on Windows Server](docs/guides/deploy-windows.md) · [GitHub Enterprise](docs/guides/github-enterprise.md) · [Upgrade and rollback](docs/guides/upgrade.md) · [Maintain the patch series](docs/guides/patches.md)
- **Reference:** [Bridge CLI](docs/reference/bridge-cli.md) · [PowerShell scripts](docs/reference/scripts.md) · [Configuration](docs/reference/config.md) · [Bridge wire format](docs/reference/bridge-signing.md)

## Releases

Tags are `torbit-v<upstream>+<overlay>`, for example `torbit-v0.6.0+1`. `VERSION` must match the tag without the `torbit-v` prefix. Releases before the rename to `torbit` (`0.3.0+1`–`0.4.1+2`) carry legacy `worbit-v*` tags.

Each release contains:

- `torbit-windows-x86_64-<version>.zip`
- `torbit-bridge-windows-x86_64-<version>.exe`
- `SHA256SUMS`
- `SHA256SUMS.sig` — Ed25519 signature over `SHA256SUMS` from `torbit-v0.6.0+7` onward; verify with [`torbit-release.pub.pem`](torbit-release.pub.pem) (see [Release checksum signing](docs/reference/release-signing.md)).

## Layout

```text
patches/        ordered upstream patches (see patches/README.md)
scripts/        bootstrap, verify, apply, build, package, docs check
windows/        native-service install/uninstall helpers and env example
packages/torbit-bridge/   Outlook bridge Go + mygo app & CLI (torbit-bridge.exe)
docs/           quick starts, Learn, guides, and reference
tests/          binary, service, and bridge signing test vectors
.github/        build, patch-verification, and release workflows
```

## Upstream contributions

The generic pieces belong upstream. `torbit` keeps the fork [`t128n/orbit`](https://github.com/t128n/orbit) as the authoring and PR vehicle; its `main` mirrors upstream and feature branches carry the work. This repository only pins and builds.

## License

`torbit` patches and scripts are Apache-2.0. Built binaries contain Orbit and remain subject to Orbit's Apache-2.0 license and notices. See [LICENSE](LICENSE) and [NOTICE](NOTICE).
