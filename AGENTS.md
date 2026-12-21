# AGENTS.md

`torbit` is Torben's unofficial fork of [coollabsio/orbit](https://github.com/coollabsio/orbit),
reproducible Windows builds of Orbit plus a native Windows Service, GitHub Enterprise support, and
an optional Outlook bridge. Orbit's server is Go; upstream source is never vendored here. This
repo pins one upstream tag (`upstream.lock`), applies an ordered patch series (`patches/`), and
builds a Windows binary plus install scripts. See [GLOSSARY.md](GLOSSARY.md) for canonical terms
and [docs/README.md](docs/README.md) for the full docs index.

## Layout

```text
patches/        ordered upstream patches, never hand-edited (see patches/README.md)
scripts/        bootstrap, verify, apply, build, package, docs check (PowerShell + bun)
windows/        native-service install/uninstall helpers and env example
packages/torbit-bridge/   Outlook bridge Go + mygo app & CLI (torbit-bridge.exe)
docs/           quick starts, Learn, guides, reference, and docs/agents/wiki (agent memory)
tests/          binary, service, and bridge signing test vectors
.github/        build, patch-verification, and release workflows
```

## Patch workflow

Never hand-edit a `.patch` file in `patches/`. Patches are authored and rebased as a linear commit
stack on `t128n/orbit`, then exported with `git format-patch`. Start with
[patches/README.md](patches/README.md) for what each patch does, and
[docs/guides/patches.md](docs/guides/patches.md) for rebasing the whole series onto a new upstream
tag.

## Verification

Run before committing changes in scope:

- `bun scripts/check-docs.ts` — link/anchor, coverage (bridge CLI, PowerShell scripts, config
  settings), cross-link, and URL/redirect checks across all docs. Must pass.
- `cd packages/torbit-bridge && go test ./...` (and `go vet ./...`) for bridge changes.
- `./scripts/verify.ps1` then `./scripts/apply.ps1` (PowerShell, Windows) to confirm the patch
  series still applies cleanly after a patch or `upstream.lock` change.
- `./scripts/build.ps1` / `./scripts/build-bridge.ps1` / `./scripts/package.ps1` (PowerShell,
  Windows) to confirm the full build and packaging.

## Conventions

- Tags are `torbit-v<upstream>+<overlay>`, for example `torbit-v0.6.0+1`; `VERSION` must match the
  tag without the `torbit-v` prefix. `worbit-v*` tags are legacy (pre-rename).
- Never vendor upstream Orbit source into this repository.
- Never hand-edit a file under `patches/`; re-export it from the authoring fork.
- Keep one feature per patch; use an unmanaged `torbit_*` table instead of a database migration
  for torbit-only schema.
- Record durable decisions and historical observations in
  [docs/agents/wiki/index.md](docs/agents/wiki/index.md), not as new top-level docs.
