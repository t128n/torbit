# Bridge wire format (`torbit-bridge-v1`)

Reference contract between the [Outlook bridge](../learn/index.md#outlook-bridge) (`packages/torbit-bridge/`, Rust) and the Orbit server patch. The server is the Go code added by the [patch series](../learn/index.md#the-unvendored-overlay). Both sides must pass [`tests/bridge-vectors.json`](../../tests/bridge-vectors.json).

## Request

### `POST /api/v1/mail/inbound/bridge/{device_id}`

```http
POST /api/v1/mail/inbound/bridge/{device_id}
X-Torbit-Timestamp: <unix seconds>
X-Torbit-Nonce: <nonce>
X-Torbit-Signature: <base64 signature>

<raw MIME message bytes>
```

Delivers one raw RFC 5322 message for the [device](../learn/index.md#outlook-bridge) identified by `{device_id}` (a lowercase hyphenated UUID returned at [enrollment](../learn/index.md#outlook-bridge)).

- The body is the raw MIME message, byte for byte, with no re-encoding.
- Each `X-Torbit-*` header must appear once (header names are case-insensitive on the wire).
- Envelope/header recipients are ignored for routing; Orbit delivers to the mailbox bound to the device.

### Signed string

```text
torbit-bridge-v1
1790000000
AAECAwQFBgcICQoLDA0ODw
7c1d2e3a-4b5f-4a6b-8c7d-9e0f1a2b3c4d
<64 hex characters>
```

Five UTF-8 lines joined by single LF (`0x0A`) with no trailing newline: `torbit-bridge-v1`, Unix seconds timestamp, nonce (`8`–`64` chars from `[A-Za-z0-9_-]`), lowercase `device_id`, and lowercase hex SHA-256 of the raw body bytes. See [Outlook bridge](../learn/index.md#outlook-bridge).

### Signature and timestamp window

```text
Key:       ECDSA NIST P-256 (secp256r1)
Digest:    SHA-256 over the UTF-8 signed string
Format:    IEEE-P1363 (r || s, 64 bytes), standard base64 (88 chars)
PublicKey: SubjectPublicKeyInfo (SPKI) DER, base64 (91 bytes)
Window:    |server_now - timestamp| <= 300 seconds
```

The server caches `(device_id, nonce)` pairs in memory for at least `600` seconds after signature and timestamp checks pass; replays return `401`. See [Outlook bridge](../learn/index.md#outlook-bridge).

### Verification order

```text
1. Feature enabled (registry path + instance mail) -> 404 (503 if unreadable)
2. device_id in registry                            -> 404 (503 if unreadable)
3. Device not revoked                               -> 401 (code: device_revoked)
4. Headers present once and well-formed             -> 401
5. Body slot (10 s) and body read (30 s)            -> 503 / 408 / 400
6. Body size <= 2 MiB (2,097,152 bytes)             -> 413
7. Signature verifies                               -> 401
8. Timestamp within +/-300 s                        -> 401
9. Member active and mailbox active                 -> 401
10. Nonce not previously seen                       -> 401
11. Store through mail intake pipeline              -> 503 on error, 200 on success
```

The bridge treats `200` as done. It retries network errors, `408`, `429`, and any `5xx` with backoff, and records every other status as permanent for that message. See [Outlook bridge](../learn/index.md#outlook-bridge).

### Authentication results and test vectors

```text
Regenerate: node tests/generate-bridge-vectors.mjs > tests/bridge-vectors.json
Bridge:     cargo test --locked                  (in packages/torbit-bridge/)
Server:     go test ./server/internal/mailbridge (in the patched Orbit checkout)
```

The server tests use a copy of the vectors that patch `0005` carries; regenerate both together. Bridge deliveries store neutral SPF, DKIM, and DMARC verdicts (`none`). The server doesn't rewrite the message; the current bridge builds it without the original transport headers. See [Outlook bridge](../learn/index.md#outlook-bridge) for why.
