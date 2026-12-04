# Outlook bridge quick start

Enroll a Windows PC and start delivering classic desktop Outlook mail to Orbit using the [Outlook bridge](../learn/index.md#outlook-bridge).

This quick start assumes an Orbit administrator has enabled [`ORBIT_MAIL_BRIDGE_REGISTRY_PATH`](../reference/config.md#orbit_mail_bridge_registry_path) on the server and given you the server URL and workspace ID.

## 1. Install `msoutlook-mcp`

Install [`msoutlook-mcp`](https://github.com/t128n/msoutlook-mcp) 0.2.0 or later on the PC, run `msoutlook-mcp setup` (leave sending off and accept its [logon task](../learn/index.md#outlook-bridge)), then run `msoutlook-mcp install`.

Verify the daemon is connected to classic Outlook from a non-elevated PowerShell prompt:

```powershell
Invoke-RestMethod http://127.0.0.1:28471/health
```

The response must report `"status": "connected"`.

## 2. Copy your Orbit session cookie

Sign in to Orbit in a browser and copy the value of the `__Host-orbit_session` cookie (or create an Orbit API token).

## 3. Run `torbit-bridge setup`

Open a non-elevated PowerShell prompt in the `bridge\` folder of the release zip and run [`torbit-bridge setup`](../reference/bridge-cli.md#setup):

```powershell
.\torbit-bridge.exe setup
```

[`setup`](../reference/bridge-cli.md#setup) verifies `msoutlook-mcp`, completes [enrollment](../learn/index.md#outlook-bridge), registers the per-user [logon task](../learn/index.md#outlook-bridge), and runs [`doctor`](../reference/bridge-cli.md#doctor). Keep classic Outlook open and signed in while you are logged in to Windows.
