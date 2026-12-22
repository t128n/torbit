# Release checksum signing

Reference for how `torbit` signs a release's `SHA256SUMS` and how [`torbit-bridge upgrade`](bridge-cli.md#upgrade) verifies that signature before trusting any hash in it. See [Outlook bridge](../learn/index.md#outlook-bridge) for why the bridge self-upgrades at all, and [Upgrade and rollback](../guides/upgrade.md#verify-the-download) for the manual verification command.

## Key

```text
Algorithm:   Ed25519
Public key:  torbit-release.pub.pem (repository root), SubjectPublicKeyInfo (SPKI) PEM
Raw key:     32 bytes, base64 `/qpYaTA79eRClhMrmGLn//TPugoC3SsCXSA1QXddQms=`
Private key: GitHub Actions repository secret `TORBIT_RELEASE_SIGNING_KEY` (PKCS#8 PEM)
```

The private key never leaves GitHub Actions and is read only by the `publish` job in [`release.yml`](../../.github/workflows/release.yml), directly into the memory of a small Go program ([`scripts/sign`](../../scripts/sign)) — passed by environment variable, never as a command-line argument, never written to disk, logged, or printed. That job fails if the secret is unset. The `build` job (`workflow_call`'d [`_build-and-test.yml`](../../.github/workflows/_build-and-test.yml)) never sees this secret and keeps `contents: read`; forked-repository pull requests can't reach it either.

`scripts/sign` exists instead of shelling out to OpenSSL because the OpenSSL version bundled with `windows-latest` (via Git for Windows) isn't guaranteed to be OpenSSL 3 with `pkeyutl -rawin` support, while Go is already a required toolchain for this repository. It produces and consumes the same raw-signature format OpenSSL 3 does, so either tool can check the other's output (see [Signature](#signature)).

## Signature

```text
Format: raw 64-byte Ed25519 signature over the exact bytes of SHA256SUMS
Asset:  SHA256SUMS.sig, published alongside SHA256SUMS on every release from `torbit-v0.6.0+7`
```

Verify a downloaded `SHA256SUMS` by hand with OpenSSL 3, using the committed [`torbit-release.pub.pem`](../../torbit-release.pub.pem):

```powershell
openssl pkeyutl -verify -pubin -inkey torbit-release.pub.pem -rawin -in SHA256SUMS -sigfile SHA256SUMS.sig
```

Releases before `torbit-v0.6.0+7` published `SHA256SUMS` with no `SHA256SUMS.sig`; verify those by SHA-256 hash alone, and install them by hand — `torbit-bridge upgrade` refuses to install an unsigned release automatically.

## In CI

The `publish` job:

1. Downloads the build artifacts (`SHA256SUMS` among them) from the `build` job.
2. Builds `scripts/sign` and runs `torbit-sign sign -in SHA256SUMS -out SHA256SUMS.sig`, which reads the private key from `TORBIT_RELEASE_SIGNING_KEY`.
3. Immediately self-checks with `torbit-sign verify -pub torbit-release.pub.pem -in SHA256SUMS -sig SHA256SUMS.sig` — the same check a human runs with OpenSSL above — and fails the job if it doesn't verify.
4. Uploads `SHA256SUMS.sig` as a release asset alongside the zip, the two `.exe` assets, and `SHA256SUMS`.

## The bridge's embedded trust list

`packages/torbit-bridge` hardcodes the same raw public key as a package-level Go var, `trustedReleaseSigningKeys` in [`trustedkeys.go`](../../packages/torbit-bridge/trustedkeys.go), a list so a future key rotation can carry two keys at once. It doesn't read `torbit-release.pub.pem` with `go:embed`, because `go:embed` can only reach files inside its own module and that file lives at the repository root, outside `packages/torbit-bridge`. `TestTrustedReleaseSigningKeysMatchesCommittedPublicKey` in `trustedkeys_test.go` parses `torbit-release.pub.pem` and asserts it matches an entry in `trustedReleaseSigningKeys`, so the committed file and the embedded key can't drift apart; it runs with the rest of `go test ./...` in the bridge's existing CI jobs (the `windows` job in `_build-and-test.yml` and the `bridge` job in [`build.yml`](../../.github/workflows/build.yml)).

`torbit-bridge upgrade` downloads `SHA256SUMS` and `SHA256SUMS.sig` for the target release, verifies the signature against `trustedReleaseSigningKeys` before parsing any hash out of `SHA256SUMS`, and only then verifies the downloaded binary's SHA-256 hash. It refuses with a clear error if the release has no `SHA256SUMS.sig`, if the signature doesn't verify, or if the hash doesn't match — `--repo` changes which repository's releases it checks, but verification always uses the keys embedded in the running binary, never anything fetched from that repository.

## Rotating the key

1. Generate a new Ed25519 keypair and store its PKCS#8 private key as the `TORBIT_RELEASE_SIGNING_KEY` repository secret (replacing the old value).
2. Commit the new public key as `torbit-release.pub.pem`.
3. Append the new raw key (not replace) to `trustedReleaseSigningKeys` in `trustedkeys.go`, so bridges still on an older release the old key signed keep upgrading.
4. Drop the old key from `trustedReleaseSigningKeys` only once every release it signed is out of support.
