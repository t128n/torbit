# Overlay maintainer quick start

Build `torbit-windows-x86_64-<version>.zip` from [`upstream.lock`](../reference/config.md#upstreamlock) and the [patch series](../learn/index.md#the-unvendored-overlay).

This quick start requires Windows 10/11 or Windows Server 2022/2025 with Go `1.27.3` (for Orbit and the Outlook bridge), Bun `1.4.4`, Git for Windows, and PowerShell 7. The bridge is pure Go (no CGO), so it needs no C toolchain.

## 1. Clone and bootstrap upstream

```powershell
git clone https://github.com/t128n/torbit
Set-Location torbit
./scripts/bootstrap.ps1
```

[`bootstrap.ps1`](../reference/scripts.md#bootstrapps1) checks out the pinned [upstream](../learn/index.md#the-unvendored-overlay) commit into `.work/orbit`.

## 2. Verify and apply the patch series

```powershell
./scripts/verify.ps1
./scripts/apply.ps1
```

[`verify.ps1`](../reference/scripts.md#verifyps1) checks that every patch in `patches/series` applies cleanly without modifying the working tree, and [`apply.ps1`](../reference/scripts.md#applyps1) applies them.

## 3. Build and package

```powershell
./scripts/build.ps1
./scripts/build-bridge.ps1
./scripts/package.ps1
```

[`build.ps1`](../reference/scripts.md#buildps1) builds the web UI and `orbit.exe` (Go, without CGO), [`build-bridge.ps1`](../reference/scripts.md#build-bridgeps1) compiles `torbit-bridge.exe`, and [`package.ps1`](../reference/scripts.md#packageps1) writes `artifacts/torbit-windows-x86_64-<version>.zip`, `artifacts/torbit-bridge-windows-x86_64-<version>.exe`, and `artifacts/SHA256SUMS`.
