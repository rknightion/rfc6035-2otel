---
description: Verify downloaded release binary archives with Cosign and SHA-256 checksums before running them.
kind: guide
reader: operator
---

# Verification

Verify a downloaded release binary archive before running it.

## Release binaries

From the [GitHub releases](https://github.com/rknightion/rfc6035-2otel/releases) page,
download your platform archive, `rfc6035-2otel_<version>_SHA256SUMS`, and
`rfc6035-2otel_<version>_SHA256SUMS.sigstore.json` into an empty directory. Use the release
version without the leading `v`.

For assets published by the stable release workflow, use the full commit SHA pinned for
`binaries.yml` in
[`.github/workflows/release-please.yml`](https://github.com/rknightion/rfc6035-2otel/blob/main/.github/workflows/release-please.yml)
at the release tag. For assets rebuilt from `main`, use the pin in
[`.github/workflows/release-assets.yml`](https://github.com/rknightion/rfc6035-2otel/blob/main/.github/workflows/release-assets.yml)
at the commit that ran the rebuild. Do not take the expected signer SHA from the bundle
itself.

From the download directory, verify the checksum manifest with Cosign v3, then check the
archive against it. The certificate names the shared release workflow, so also check the
calling repository and branch:

```sh
version='<version>'
workflow_sha='<binaries-workflow-sha>'
manifest="rfc6035-2otel_${version}_SHA256SUMS"

cosign verify-blob \
  --bundle "${manifest}.sigstore.json" \
  --certificate-identity "https://github.com/rknightion/.github/.github/workflows/binaries.yml@${workflow_sha}" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  --certificate-github-workflow-repository rknightion/rfc6035-2otel \
  --certificate-github-workflow-ref refs/heads/main \
  "$manifest" &&
  sha256sum --check --ignore-missing "$manifest"
```

On macOS, use `shasum -a 256 --check --ignore-missing "$manifest"` in place of `sha256sum`.
Extract the archive only if Cosign prints `Verified OK` and the checksum check reports `OK`
for your archive. The separate SLSA provenance attachment (`${manifest}.intoto.jsonl`) is
unchanged.
