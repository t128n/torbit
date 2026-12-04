# Maintain the patch series

Rebase `torbit`'s [patch series](../learn/index.md#the-unvendored-overlay) onto a new **upstream** Orbit tag and export clean patches from the authoring fork.

This guide assumes you understand [The unvendored overlay](../learn/index.md#the-unvendored-overlay) and [Unmanaged database tables](../learn/index.md#unmanaged-database-tables). For a first build from the pinned tag, see the [Overlay maintainer quick start](../quick-starts/maintainer.md).

## 1. Rebase in the authoring fork

In your clone of `t128n/orbit`:

```bash
git fetch upstream --tags
git switch -c rebase/v0.6.0 upstream/v0.6.0
git cherry-pick <feature-commits>
```

Resolve conflicts with `git rerere` enabled, build and test on Windows, then export the series:

```bash
git format-patch upstream/v0.6.0..HEAD --output-directory ../torbit/patches
```

## 2. Update `torbit` metadata

1. Rename exported patches to `NNNN-type-slug.patch` and update `patches/series`.
2. Update `tag`, `commit`, and `verified` in [`upstream.lock`](../reference/config.md#upstreamlock) and update `VERSION`.
3. Run [`bootstrap.ps1`](../reference/scripts.md#bootstrapps1), [`verify.ps1`](../reference/scripts.md#verifyps1), [`apply.ps1`](../reference/scripts.md#applyps1), [`build.ps1`](../reference/scripts.md#buildps1), and [`package.ps1`](../reference/scripts.md#packageps1) to confirm the build and tests pass.

## 3. Rules for keeping the series small

- Keep one feature per patch and put new code in new modules.
- Never add SQLx migrations; use an [unmanaged table](../learn/index.md#unmanaged-database-tables) with a `torbit_*` prefix.
- Never hand-edit `.patch` files; re-export from `t128n/orbit`.
- Delete a patch when upstream accepts the feature.
