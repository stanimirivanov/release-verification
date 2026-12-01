# Consumer staging replay in CI

Use the approved replay digest and the exact Argus executable pinned in the
bundle. The replay starts isolated Microcks simulations and runs with both
Perfeng providers stopped.

An operator provisions the `staging-replay` GitHub environment and sets
`RV_STAGING_ALLOWED_SIGNERS` to the trusted public-key allowlist for the
`perfeng` and `argus-assertion-owner` principals. Restrict the environment to
`main`. Keep the signing keys with their respective owners. [Staging review and
approval commands](../README.md#review-and-approve-a-staging-bundle)

The publisher uploads an artifact named `approved-staging-replay` in a
Release Verification workflow run. At the root of the artifact, include:

- `bundle.json` with the exact accepted bundle bytes.
- `review.json` with the exact review document signed by both owners.
- `perfeng.sig` and `argus.sig` with the corresponding detached signatures.
- `argus-catalog` with the exact pinned runner executable.

Dispatch **Consumer staging replay** on `main` with that workflow run ID and
the approved bundle SHA-256. The workflow loads the trusted public keys from
the environment, verifies both signatures, and runs all four offline cases.
The `consumer-staging-result` artifact records replay status and the
signer identities. A new bundle digest needs a new signed review.

Other consumer CI systems can use the same entry point on a Linux host with
Docker, Go's built `rv` executable, OpenSSH and `jq`. Provide the trusted
allowed-signers file separately, and ensure the pinned runner is executable.

```sh
scripts/consumer-staging.sh "$ARTIFACT_DIR" "$APPROVED_SHA256" "$TRUSTED_SIGNERS" \
  "$REPLAY_REPORT" "$RV"
```
