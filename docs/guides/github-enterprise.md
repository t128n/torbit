# Configure GitHub Enterprise

Connect `torbit` to GitHub Enterprise Server (GHES) or GitHub Enterprise Cloud with data residency (GHEC), either via the manifest flow or manual GitHub App registration.

This guide assumes you understand [GitHub Enterprise host binding](../learn/index.md#github-enterprise-host-binding).

## 1. Set [`ORBIT_GITHUB_URL`](../reference/config.md#orbit_github_url)

Set [`ORBIT_GITHUB_URL`](../reference/config.md#orbit_github_url) in your [env file](../learn/index.md#native-windows-service) before creating any GitHub App, sign-in provider, or task link:

```dotenv
ORBIT_GITHUB_URL=https://acme.ghe.com
```

Restart the service if it is already running (`Restart-Service Orbit`).

## 2. Create the GitHub App (manifest flow)

1. Open `https://<github-host>/settings/apps/new` as an organization owner.
2. Follow the manifest flow presented by Orbit.
3. Grant the repository permissions Orbit requests (**Issues: Read-only**, **Pull requests: Read-only**).
4. Install the App on the target repositories.
5. Ensure GitHub can reach `https://<orbit-origin>/api/v1/integrations/github/webhook`.

## 3. Manual GitHub App import (when manifest flow is blocked)

If your GitHub Enterprise organization restricts personal app creation or blocks the manifest callback, create the App manually on GitHub with the webhook URL above, download its `.pem` private key, and register it via the Orbit API:

```powershell
$workspaceId = "<workspace-id>"
$body = @{
    app_id         = 123456
    slug           = "orbit"
    private_key    = Get-Content "C:\Temp\private-key.pem" -Raw
    webhook_secret = "<webhook-secret>"
    client_id      = "<client-id>"      # optional, together with client_secret
    client_secret  = "<client-secret>"
} | ConvertTo-Json -Depth 10

Invoke-RestMethod -Method Post `
    -Uri "https://<orbit-origin>/api/v1/workspaces/$workspaceId/github/manual-registration" `
    -Headers @{
        "Cookie"       = "__Host-orbit_session=<session-token>"
        "Content-Type" = "application/json"
    } `
    -Body $body
```

You must authenticate as a workspace owner or admin, and the server needs an [app key](../learn/index.md#native-windows-service).

- `client_id` and `client_secret` are the App's OAuth credentials. Supply both to enable pull request reviews right away, or neither.
- To let Orbit create the webhook secret, omit `webhook_secret` and send `generate_webhook_secret = $true`. Orbit does not return the generated value, so use this only when you do not need to configure the same secret on GitHub.
- Unknown fields are rejected. A workspace that already has an App gets `409 github_app_exists`. An App ID that another workspace on the same server has registered gets `409 github_app_id_in_use`.

## 4. Verify

- The manifest conversion or manual registration stores an App ID, slug, and private key.
- A test issue with the configured project label appears as an Orbit task.
- Sign-in with GitHub redirects to `https://<github-host>`, not `github.com`.
