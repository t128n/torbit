# Patch inventory

Base: **Orbit v0.6.0**, commit `0b1a26ec9ecc886559c16ead2668a55da0c6dfa9`. The server is Go.

The series is linear: each patch is built on top of all earlier ones, and
[`series`](series) lists every patch in apply order.

| Patch | Upstream | Contents |
|---|---|---|
| `0001-feat-windows-native-service.patch` | #81 | Windows portability, native SCM service, env file, `ORBIT_LOG_FILE`, Windows DNS server discovery |
| `0002-feat-github-enterprise-host.patch` | #82 | Configurable GHES/GHEC host, derived endpoints, host binding, outbound proxy regression test |
| `0003-feat-manual-github-app-registration.patch` | local | Manual GitHub App registration API, with optional OAuth client credentials |
| `0004-feat-bridge-device-enrollment.patch` | local | Bridge device registry, enrollment API, `.bridge.invalid` mailbox |
| `0005-feat-bridge-signed-delivery.patch` | local | Signed bridge delivery endpoint |
| `0006-feat-web-fork-notice.patch` | local | Dismissible "unofficial fork of Orbit" toast shown when the web app opens |
| `0007-fix-mail-html-frame-coop.patch` | local | Sandboxed mail view document gets `COOP: unsafe-none` so the reading pane iframe renders |
| `0008-chore-web-pele-diagrams.patch` | local | Mermaid diagrams drawn by Pele (pele.run) instead of Mermaid.js |
| `0009-feat-poll-public-token.patch` | local | Live poll mode for form views: per-poll capability token, no-account votes under a sentinel user, presenter tally with persistent participant link, CORS + Bearer and aggregated words (torbit#52 spike, #54) |

Not included: the outbound proxy patch of the `v0.5.x` series (Go's default
transport already reads `HTTPS_PROXY`, `HTTP_PROXY` and `NO_PROXY`; 0002 tests
this) and the chat GIF picker.

Torbit-only endpoints are registered as undocumented routes. No patch changes
Orbit's OpenAPI file, adds a migration, or breaks the downward package-layer
rule; `TestRoutesMatchOpenAPI` and `TestPackagesImportOnlyDownward` check the
first and last.

## 0001 details

Code, under `server/`:

- `cmd/orbit/service*.go` — `orbit service install|uninstall`, the
  `__service-run` dispatcher, and SCM `Stop`/`Shutdown` wired to graceful
  shutdown.
- `cmd/orbit/main.go`, `cmd/orbit/clap.go` — `--env-file` and `ORBIT_ENV_FILE`
  for every command. Values from the file replace process variables and are
  exported to the process, so `RUST_LOG` and the proxy variables work too.
- `cmd/orbit/exec_*.go` — `orbit db` runs a child process on Windows.
- `cmd/orbit/devdata.go` — the development reset checks rooted paths without a
  drive letter (`\data`) on the current drive.
- `internal/platform/config/` — the env file parser; `ORBIT_LOG_FILE`.
- `internal/platform/db/` — `LockFileEx` database lock, hard-link check, and
  `file:///C:/...` SQLite URIs.
- `internal/platform/backup/` — `LockFileEx`, `FILE_SHARE_DELETE` on staged
  files, retry on sharing violations.
- `internal/platform/observability/` — `ORBIT_LOG_FILE` (append, falls back to
  stdout).
- `internal/platform/sysdns/` — DNS servers from `/etc/resolv.conf` or the
  active Windows adapters, used by `internal/mail` and `internal/maildns`.
- `tools/diffharness/` — build constraints so the module compiles for Windows.

The env file is recorded in the service launch arguments, so a reboot does not
depend on machine-wide `ORBIT_*` variables:

```text
orbit.exe __service-run --name Orbit --env-file C:\ProgramData\Torbit\config\torbit.env
```

## 0002 details

Code, under `server/internal/`:

- `platform/githubhost/` — host validation and derived endpoints.
- `platform/githubbinding/` — the immutable host binding.
- `platform/config/` — `ORBIT_GITHUB_URL`.
- `app/`, `identity/`, `integrations/`, `github/`, `tasks/`, `admin/`,
  `tokenapi/` — sign-in, 2FA, App manifest, installation, API and issue/pull URLs
  use the configured host; handlers answer `503 github_host_mismatch` when the
  binding differs.
- `httpx/security.go` — CSP `form-action` includes the host.

The binding table is created by code, not by a migration:

```sql
CREATE TABLE IF NOT EXISTS torbit_github_host_binding (
    singleton BIGINT PRIMARY KEY CHECK (singleton = 1),
    origin TEXT NOT NULL
);
```

That keeps `schema_migrations` at the stock Orbit version. The `torbit_` prefix
avoids a collision if upstream ever adds its own binding table.

Before the rebrand the table was `worbit_github_host_binding`. At startup, in one
write transaction, an old table is renamed with `ALTER TABLE ... RENAME TO` when
the new one does not exist (this keeps the row, so the host binding stays
immutable). The step is idempotent and safe on fresh installs. A worbit build
cannot find the renamed table.

Proxy tests: `github/proxy_test.go` and `identity/proxy_test.go`.

## 0003 details

`internal/integrations/manual_registration.go` adds an endpoint for situations
where the manifest flow is not available:

```text
POST /api/v1/workspaces/{workspace_id}/github/manual-registration
```

Fields: `app_id`, `slug`, `private_key`, `webhook_secret`, optional
`generate_webhook_secret`, and optional `client_id` with `client_secret` (both or
neither). Unknown fields are rejected. See
[Configure GitHub Enterprise](../docs/guides/github-enterprise.md#3-manual-github-app-import-when-manifest-flow-is-blocked).

## 0004 details

Device enrollment for the Torbit Outlook bridge. Off unless
`ORBIT_MAIL_BRIDGE_REGISTRY_PATH` is set and mail is on for the instance;
otherwise the routes answer 404.

```text
POST   /api/v1/workspaces/{workspace_id}/mail/bridge/devices            {name, public_key}
GET    /api/v1/workspaces/{workspace_id}/mail/bridge/devices
DELETE /api/v1/workspaces/{workspace_id}/mail/bridge/devices/{device_id}
```

- A session cookie or a personal `orb_*` API token of the same workspace. Token
  scopes are not checked. Service-account tokens get 403.
- A member sees and revokes their own devices; a mail manager can revoke any
  device of the workspace.
- The registry (`internal/mailbridge/`) is one JSON file in the `v0.5.x` format,
  written atomically; a missing file means no devices.
- Each workspace gets a verified domain
  `<workspace id without hyphens>.bridge.invalid` and each enrolled member a
  personal mailbox on it (a member with a personal mailbox keeps it).
- The mail DNS checker (`internal/maildns/checker.go`) skips `*.invalid`.

## 0005 details

`POST /api/v1/mail/inbound/bridge/{device_id}`, format `torbit-bridge-v1`
([reference](../docs/reference/bridge-signing.md)). Verification is in
`internal/mailbridge/delivery.go` and `internal/mailroutes/bridge.go`; accepted
messages enter `internal/mailintake` with a `bridge` source and neutral
authentication results. `internal/mailbridge/testdata/bridge-vectors.json` is a
copy of [`tests/bridge-vectors.json`](../tests/bridge-vectors.json); keep the two
identical.

## 0006 details

`apps/web/src/app/ForkNotice.tsx` shows a toast when the web app opens: "torbit is
Torben's unofficial fork of Orbit and is not affiliated with or supported by
coollabsio." It links upstream Orbit and this repository. Dismissing it (button,
close or swipe) stores `torbit:fork-notice-dismissed:v1` in `localStorage`; with
blocked storage it shows every time. The logic is in `forkNoticeState.ts`, with
unit tests. The mobile app is not built by this repository, so it is not ported.

## 0007 details

Orbit sets `Cross-Origin-Opener-Policy: same-origin` on every response. An iframe
must not load such a response, so the web reading pane showed a broken document
instead of `/api/v1/mail/content/{token}` (torbit issue #23). A handler that sets
its own CSP (the sandboxed mail view document) now gets
`Cross-Origin-Opener-Policy: unsafe-none` and no `X-Frame-Options`; every other
response is unchanged. The `frame-src 'self'` half of the `v0.5.x` patch is part
of Orbit `v0.6.0`. Code: `server/internal/httpx/security.go`. The fix is generic
and belongs upstream.

## 0008 details

Mermaid diagrams (code blocks in tasks, comments, chat and docs) are drawn by
[Pele](https://pele.run) instead of Mermaid.js: same Mermaid syntax, a tenth of
the bundle (230 kB against 1.6 MB gzip), no dependencies. Code:

- `apps/web/src/components/common/MermaidDiagram.tsx` — `render()` draws the
  SVG synchronously. Pele references `--pele-*` variables and writes no
  `<style>`; its style attributes are allowed (`style-src-attr
  'unsafe-inline'`).
- `apps/web/src/index.css` — the `--pele-*` variables mapped to the app colours.
- `apps/web/package.json`, `bun.lock` — `pele` for `mermaid`.

## 0009 details

A form view can be opened as a live poll (torbit#52 spike): the presenter enables it, gets a
per-poll capability token for the link/QR (`/poll/<workspace>/<database>/<view>?t=<token>`), and
closes it when the vote is over. Respondents need no account; the public routes never consult the
session, so a signed-in member following the link is recorded exactly like a non-member
(uniform-anon). The stock form config is unchanged (no new `FormAccess` value): the token hash
(SHA-256) and — since torbit#54, so the tally can always rebuild the participant link — the
plaintext token beside it, plus the enabled flag, live in the unmanaged `torbit_poll_views`
table, created at startup; a table created by the released 0009 gains the plaintext column
idempotently at startup (SQLite and Postgres), and a legacy enabled poll rotates its token once,
persisting hash + plaintext, on its first presenter tally retrieval (the old link then 404s).
Storing `token_plain` beside `token_hash` is a deliberate decision, not an oversight (see
[decisions.md](../docs/agents/wiki/decisions.md)): it is what lets the presenter tally always
rebuild the participant link without asking the presenter to re-enable the poll. It means anyone
with database read access (an admin, a backup, a leaked dump) can read a live poll's token
directly, same as any other capability-link token stored for lookup; there is no additional
hashing-at-rest for this value.
Votes are rows created by a lazily seeded sentinel
service user per workspace (suspended, random unusable password hash, `member` role — it cannot
sign in, and `access.Require` does not check suspension, so `open()` accepts it); the internal
rows are attributed to that sentinel, and the UI labels the page "No account needed; votes stored
without your name; presenter sees totals", never "anonymous". One vote per voter:
`torbit_poll_votes` stores the SHA-256 of the client-generated per-poll voter UUID
(localStorage) with `UNIQUE (view_id, voter_hash)`; a repeat is 409. The hourly limit counts per
voter hash, not per sentinel actor (whose stock audit-counted limit would cap the whole poll at
30/hour); the stock closed-form check and the `MaxRows` cap still apply, all in the submit
transaction. The presenter tally (`GET …/poll/results`) counts poll-submitted rows only —
per-option counts for choice questions, response counts otherwise, and for free-text (`text`)
questions a `words` list of aggregated `{text, count}` with count ≥ 1 (lowercase terms preserve
short phrases; comma, semicolon, newline, and slash separators split entries, while entries over
five words or 50 characters fall back to individual words; results sort count desc then text asc,
are capped at 50, and have no stopword filtering)
— with no voter ids, row ids or raw answers beyond those words. Since torbit#54 the tally is
additive: it also carries `state` (`open`/`closed`) and, while open only, `participant_url`
built from the configured instance public origin (never `Host`/`Origin` headers), stable across
calls until close or re-enable; the presenter panel renders that link from the tally, so
reopening it needs no re-enable. The tally route alone accepts a same-workspace
`Authorization: Bearer orb_*` token with `docs:read` in addition to the session (database read
access still applies; the poll capability `?t=` never authorizes it) and answers CORS for that
route only (`Access-Control-Allow-Origin: *`, `GET, OPTIONS`, `Authorization, Content-Type`,
`Vary: Origin`, no credentials, unauthenticated preflight) so external decks can fetch it; the
stock platform Origin middleware already permits foreign-Origin GET/OPTIONS, so no exemption was
needed (verified full-stack in production config). Its query key sits under the database key, so
workspace-events invalidation refreshes it. Teamspace databases only for the spike: a
personal-space database is never reachable through a token. Code:
`server/internal/databases/poll.go`, `routes_poll.go`,
`apps/web/src/features/docs/database/PollPage.tsx`, `PollPresenter.tsx`, `pollApi.ts`.

Runtime behavior (performance): `EnsurePollSchema` runs at startup and records the database; a
Store whose database was not ensured (tests without `app.Build`) ensures it lazily at most once per
Store, retryable after a failure, outside request transactions. Poll requests execute no DDL.
`PollForm` and the common `PollResultsFor` path use plain read transactions (`db.Transaction`), not
`ImmediateTransaction`; a legacy enabled poll still rotates its token once in a short separate write
transaction. `PollResultsFor` counts distinct vote row ids and reads only live voted rows and their
values by joining `torbit_poll_votes` on `view_id` and `row_id` (filtering `pages.parent_id` and
`deleted_at IS NULL`, preserving fields and `position, id` order) instead of loading every live row
of the database. Write paths (`EnablePoll`, `ClosePoll`, `SubmitPoll`) keep `ImmediateTransaction`.

## Changing a patch

Work on a linear stack of commits on the pinned tag, one commit per patch, and
export with `git format-patch`; never edit a `.patch` file. See
[Maintain the patch series](../docs/guides/patches.md).

```bash
git switch -c stack v0.6.0
git am ../torbit/patches/0*.patch
# edit, then: git commit --fixup <commit> && git rebase --autosquash v0.6.0
git format-patch -1 --stdout <commit> > ../torbit/patches/NNNN-type-slug.patch
```

`verify.ps1` checks the listed series cumulatively. A patch that applies alone,
or on a partial series, is not verified.

Do not add a custom migration for torbit-only schema. Create an unmanaged
`torbit_*` table at startup instead; a custom migration makes the database
unreadable by stock Orbit.
