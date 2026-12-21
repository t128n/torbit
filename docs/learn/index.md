# Learn torbit

`torbit` packages [Orbit](https://github.com/coollabsio/orbit) for Windows Server and enterprise environments. Upstream Orbit targets Linux containers and `github.com`. Running it on Windows Server with GitHub Enterprise and Outlook mail introduces four gaps:

- Windows Server needs a service registered directly with the Service Control Manager (`SCM`), without wrapper processes.
- Enterprise GitHub instances use custom hosts (`ghe.example.com` or `*.ghe.com`) instead of `github.com`.
- Outlook users need mail delivered into Orbit without a Microsoft 365 app registration.
- Maintaining those changes in a vendored fork drifts from upstream and hides what changed.

`torbit` solves these four problems with an unvendored overlay, an unmanaged schema convention, a native Windows Service, host binding, and a signed Outlook bridge.

## The unvendored overlay

Vendoring an entire upstream codebase makes every upstream release a large merge conflict and obscures local changes.

`torbit` keeps **upstream** source out of this repository. Instead, [`upstream.lock`](../reference/config.md#upstreamlock) pins one **upstream** release tag and commit SHA, and `patches/series` lists an ordered **patch series** exported from the **authoring fork** (`t128n/orbit`).

```text
coollabsio/orbit @ upstream.lock
        +
patches/series (in order)
        =
artifacts/torbit-windows-x86_64-<version>.zip
```

[`bootstrap.ps1`](../reference/scripts.md#bootstrapps1) clones the pinned commit into `.work/orbit`, [`verify.ps1`](../reference/scripts.md#verifyps1) checks the **patch series** against a temporary git index, and [`apply.ps1`](../reference/scripts.md#applyps1) applies it before [`build.ps1`](../reference/scripts.md#buildps1) compiles `orbit.exe` with Go.

The **patch series** is linear: each patch assumes every earlier one. A patch is only known to work when the whole series applies, builds, and passes its tests together.

This overlay model unlocks all runtime features below without altering upstream history. See [Maintain the patch series](../guides/patches.md) when rebasing onto a new upstream release.

## Unmanaged database tables

Adding a custom schema migration advances `schema_migrations` past stock **Orbit**. If you later run an official **Orbit** binary against that database, it refuses to start, for example with `database schema version ... is newer than binary schema version ...`.

`torbit` never adds migrations. Any `torbit`-only state lives in an **unmanaged table** created in application code with a `torbit_*` prefix. Stock **Orbit** ignores the extra table, and the prefix prevents name collisions with future upstream features.

This convention unlocks persistent `torbit` state such as **host binding**.

## Native Windows Service

Running `orbit.exe` in a console window stops when the user signs out. Wrapping it with WinSW or NSSM adds a second process and can terminate `orbit.exe` before SQLite and HTTP connections drain.

`torbit` adds a **native Windows Service** subcommand (`orbit service install`) that registers `orbit.exe` directly with the Windows SCM. When `Stop-Service Orbit` runs, the SCM signals Orbit's shutdown token so HTTP requests and database writes drain cleanly.

Stock **Orbit** does not compile for Windows. `torbit` also replaces its Unix-only file locks and process execution, builds Windows `file:` URIs for SQLite, retries backup restores that an antivirus scanner blocks, and finds the DNS servers of the Windows network adapters for mail checks.

The [Windows installer](../reference/scripts.md#windows-installer) automates service setup: it copies `orbit.exe` to `C:\Program Files\Torbit`, sets restrictive ACLs on `C:\ProgramData\Torbit`, records the **env file** path ([`ORBIT_ENV_FILE`](../reference/config.md#orbit_env_file)) in the service launch arguments, and generates an **app key** at `ORBIT_APP_KEY_FILE` if one does not exist. Running it again over an existing install upgrades in place instead of reinstalling from scratch.

<details>
<summary>Aside: why the app key stays outside database backups</summary>

`ORBIT_APP_KEY_FILE` holds a 32-byte base64 secret used to encrypt saved credentials (SMTP passwords, GitHub App keys, and import tokens). Keeping it out of the database means a database backup alone cannot decrypt secrets; you must back up `app.key` separately to restore a database.

</details>

This unlocks production Windows deployments; see [Deploy torbit on Windows Server](../guides/deploy-windows.md).

## GitHub Enterprise host binding

Stock **Orbit** hardcodes `github.com` and `api.github.com`. Pointing it at GitHub Enterprise Server (GHES) or GitHub Enterprise Cloud with data residency (GHEC) fails, and switching a database from one GitHub host to another corrupts stored App IDs, installation IDs, and user identities.

`torbit` adds [`ORBIT_GITHUB_URL`](../reference/config.md#orbit_github_url) to rewrite every GitHub OAuth, REST, GraphQL, link-preview, and CSP origin. On the first startup, `torbit` records an origin in an [unmanaged table](#unmanaged-database-tables) (`torbit_github_host_binding`): `https://github.com` if the database already holds GitHub data, otherwise the configured origin.

```sql
CREATE TABLE IF NOT EXISTS torbit_github_host_binding (
    singleton BIGINT PRIMARY KEY CHECK (singleton = 1),
    origin TEXT NOT NULL
);
```

This **host binding** is immutable: any later startup with a different [`ORBIT_GITHUB_URL`](../reference/config.md#orbit_github_url) is refused with an error. A running server whose binding no longer matches answers GitHub requests with `503 github_host_mismatch`.

<details>
<summary>Aside: GHES versus GHEC data-residency URL rules</summary>

- [`ORBIT_GITHUB_URL`](../reference/config.md#orbit_github_url) unset or `https://github.com` uses `https://api.github.com/`.
- GHES (`https://ghe.example.com`) uses `https://ghe.example.com/api/v3/`.
- GHEC with data residency (`https://acme.ghe.com`) uses `https://api.acme.ghe.com/` (no `/api/v3`).
- The host is lowercased, and a trailing dot and `:443` are removed.
- The parser rejects HTTP, credentials, paths, query strings, fragments, and multi-label `*.ghe.com` hosts.

</details>

See [Configure GitHub Enterprise](../guides/github-enterprise.md) to set up a GitHub App on GHES or GHEC.

## Outlook bridge

A server needs a Microsoft 365 app registration to read a mailbox on its own. Organizations that don't grant one can still read mail as the signed-in user, on that user's PC.

The **Outlook bridge** (`torbit-bridge.exe`) runs on that PC. It reads the inbox through **msoutlook-mcp** and posts each message as MIME over HTTPS to Orbit.

- **msoutlook-mcp** (0.3.0 or later) signs in to Microsoft through a browser and reads mail from Microsoft Graph. The bridge starts it as a child process and talks to it over stdio, so there is no daemon or local port, and desktop Outlook isn't involved.
- **Enrollment** ([`torbit-bridge setup`](../reference/bridge-cli.md#setup)), authenticated with a session cookie or a personal API token, creates an ECDSA P-256 key file in the **bridge folder** and registers the **device** public key in Orbit's **device registry** ([`ORBIT_MAIL_BRIDGE_REGISTRY_PATH`](../reference/config.md#orbit_mail_bridge_registry_path)).
- A **sweep** lists inbox mail since the last one and delivers what it hasn't handled yet. The [desktop app](../reference/bridge-cli.md#desktop-app) sweeps every 60 seconds, and the **logon task** starts the app when you sign in. [`torbit-bridge run`](../reference/bridge-cli.md#run) does the same in a terminal.
- Every delivery is signed using the [`torbit-bridge-v1`](../reference/bridge-signing.md) **bridge wire format** with a timestamp and nonce to prevent replay.

The device key is an unencrypted file. Anyone who can read the bridge folder can sign deliveries as that device until it is revoked.

<details>
<summary>Aside: why deliveries record neutral authentication verdicts</summary>

A bridge signature proves which enrolled **device** sent the HTTP request, not who authored the email. Orbit therefore stores bridge-delivered messages with neutral SPF, DKIM, and DMARC verdicts (`none`).

The bridge also rebuilds each message from the fields `msoutlook-mcp` returns. It writes its own `Date` and `Message-ID`, and it forwards neither the original transport headers nor `Cc` recipients.

</details>
