# torbit-bridge

TypeScript source of the Outlook bridge, compiled with [Bun](https://bun.sh) into one `torbit-bridge.exe`.

- **User quick start:** [Outlook bridge quick start](../docs/quick-starts/bridge.md)
- **Architecture & concepts:** [Outlook bridge](../docs/learn/index.md#outlook-bridge)
- **CLI reference:** [Bridge CLI reference](../docs/reference/bridge-cli.md)
- **Wire format:** [Bridge wire format (`torbit-bridge-v1`)](../docs/reference/bridge-signing.md)

## Development

```text
src/main.ts, src/cli.ts           CLI entry and flag parsing
src/commands/                     lifecycle, ops, and doctor commands
src/core/                         config/state, signing, MIME rebuild, delivery, enroll/revoke, update
src/platform/windows/             CNG key (bun:ffi -> ncrypt.dll), Task Scheduler, proxy, run lock
src/platform/mcp/                 msoutlook-mcp Streamable-HTTP JSON-RPC client
src/platform/fileKeys.ts          non-Windows development stub
```

```bash
cd bridge
bun install
bun test                  # runs anywhere; includes tests/bridge-vectors.json
bun run typecheck
bun run build             # dist/torbit-bridge.exe; cross-compiles from Linux/macOS too
bun src/main.ts doctor
```
