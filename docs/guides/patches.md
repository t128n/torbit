# Maintain the patch series

Rebase `torbit`'s [patch series](../learn/index.md#the-unvendored-overlay) onto a new **upstream** Orbit tag and export clean patches from the authoring fork.

This guide assumes you understand [The unvendored overlay](../learn/index.md#the-unvendored-overlay) and [Unmanaged database tables](../learn/index.md#unmanaged-database-tables). For a first build from the pinned tag, see the [Overlay maintainer quick start](../quick-starts/maintainer.md).

## 1. Rebase in the authoring fork

In your clone of `t128n/orbit`, replay the whole series as one linear stack of commits on the new tag (here `v0.7.0`):

```bash
git fetch upstream --tags
git switch -c rebase/v0.7.0 v0.7.0
git config rerere.enabled true
git am -3 ../torbit/patches/0*.patch
```

When a patch conflicts, resolve it and run `git am --continue`. Build and test the whole stack with Go, then export it:

```bash
go build ./... && go vet ./... && go test ./...
git format-patch v0.7.0..HEAD --output-directory ../torbit/patches
```

## 2. Update `torbit` metadata

1. Rename exported patches to `NNNN-type-slug.patch` and update `patches/series`.
2. Update `tag`, `commit`, and `verified` in [`upstream.lock`](../reference/config.md#upstreamlock) and update `VERSION`.
3. Run [`bootstrap.ps1`](../reference/scripts.md#bootstrapps1), [`verify.ps1`](../reference/scripts.md#verifyps1), [`apply.ps1`](../reference/scripts.md#applyps1), [`build.ps1`](../reference/scripts.md#buildps1), and [`package.ps1`](../reference/scripts.md#packageps1) to confirm the build and tests pass.

## 3. Rules for keeping the series small

- Keep one feature per patch and put new code in new modules.
- Never add database migrations; use an [unmanaged table](../learn/index.md#unmanaged-database-tables) with a `torbit_*` prefix.
- Never hand-edit `.patch` files; re-export from `t128n/orbit`.
- Delete a patch when upstream accepts the feature.

## 4. Verify the whole series

Check the exported files, not only the branch they came from:

1. [`bootstrap.ps1`](../reference/scripts.md#bootstrapps1) then [`verify.ps1`](../reference/scripts.md#verifyps1) applies every patch in `patches/series` in order and stops at the first failure.
2. Run the Go tests on the fully applied tree. Patches that apply cleanly can still conflict in behavior.
3. Set `ORBIT_TEST_POSTGRES_URL` to a Postgres server to run the database tests on both backends.

A patch checked alone, or on a partial series, is not verified. The packaging tests fail when a patch file is missing from `patches/series`.

Upstream's `server/internal/mail/smtp` tests fail intermittently and hang on macOS without any `torbit` patch, and CI excludes that package.
