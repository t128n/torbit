# Glossary

Canonical terms for `torbit`. Use each term in this one sense and with this exact spelling and casing.

## Overlay and build

- **Orbit**: The upstream application (`coollabsio/orbit`) that `torbit` packages for Windows.
- **torbit**: This project—an unvendored overlay that pins one **Orbit** release, applies a **patch series**, and builds Windows binaries and install scripts.
- **worbit**: The former name of **torbit** prior to `0.4.1+3`.
- **upstream**: The `coollabsio/orbit` repository and its release tags.
- **upstream lock**: The `upstream.lock` file at the repository root that pins the exact **upstream** repository URL, tag, and commit SHA.
- **authoring fork**: The `t128n/orbit` fork where patches are authored and rebased before being exported to `patches/`.
- **patch series**: The ordered set of `.patch` files in `patches/` listed in `patches/series`.
- **unmanaged table**: A database table created in application code with a `torbit_*` prefix instead of an **Orbit** schema migration, keeping `schema_migrations` identical to **upstream**.
- **release signing key**: The Ed25519 key pair that signs a release's `SHA256SUMS` as `SHA256SUMS.sig`. The private half is the `TORBIT_RELEASE_SIGNING_KEY` GitHub Actions secret; the public half is committed as `torbit-release.pub.pem` and embedded in the **Outlook bridge** as `trustedReleaseSigningKeys`.

## Server and Windows Service

- **native Windows Service**: `orbit.exe` registered directly with the Windows Service Control Manager (`SCM`) via `orbit service install`, without a wrapper such as WinSW or NSSM.
- **env file**: The `KEY=VALUE` configuration file (`torbit.env` in production, or the path in `ORBIT_ENV_FILE`) read by `orbit.exe` at startup.
- **app key**: The 32-byte base64 secret (`ORBIT_APP_KEY` or the file at `ORBIT_APP_KEY_FILE`) used to encrypt saved secrets in the database.
- **host binding**: The immutable GitHub origin recorded in the `torbit_github_host_binding` **unmanaged table** on first startup with GitHub data.

## Outlook bridge

- **Outlook bridge**: `torbit-bridge.exe`, a CLI and desktop app that reads a user's inbox through **msoutlook-mcp** and delivers it to **Orbit** over HTTPS.
- **msoutlook-mcp**: The Node.js MCP server from `t128n/msoutlook-mcp` (0.3.0 or later) that reads mail from Microsoft Graph as the signed-in user. The **Outlook bridge** starts it as a child process and talks to it over stdio.
- **device**: A single user's enrolled **Outlook bridge** installation, identified by a UUID (`device_id`) and an ECDSA P-256 key stored as a file in the **bridge folder**.
- **bridge folder**: The per-user directory where the **Outlook bridge** keeps its config, delivery state, log, and device key.
- **enrollment**: The one-time registration of a **device** public key with **Orbit** using a session cookie or a personal API token.
- **sweep**: One pass of the **Outlook bridge** that lists new inbox mail and delivers it.
- **device registry**: The JSON file at `ORBIT_MAIL_BRIDGE_REGISTRY_PATH` where **Orbit** stores enrolled **devices** and their public keys.
- **logon task**: The per-user Windows Task Scheduler task `Torbit Bridge` that starts the **Outlook bridge** desktop app when you sign in.
- **bridge wire format**: The `torbit-bridge-v1` signed HTTP request contract between the **Outlook bridge** and **Orbit**.
