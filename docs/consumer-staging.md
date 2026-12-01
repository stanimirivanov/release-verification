# Consumer staging replay in CI

Use the approved replay digest and the exact Argus executable pinned in the
bundle. The replay starts isolated Microcks simulations and runs with both
Perfeng providers stopped.

An operator provisions the `staging-replay` GitHub environment and sets
`RV_STAGING_ALLOWED_SIGNERS` to the trusted public-key allowlist for the
`perfeng` and `argus-assertion-owner` principals. Restrict the environment to
`main`. Keep the signing keys with their respective owners. [Staging review and
approval commands](../README.md#review-and-approve-a-staging-bundle)

After both owners sign, place these five files in `APPROVED_DIR`:

- `bundle.json` with the exact accepted bundle bytes.
- `review.json` with the exact review document signed by both owners.
- `perfeng.sig` and `argus.sig` with the corresponding detached signatures.
- `argus-catalog` with the exact pinned runner executable.

Publish these sanitized files as assets on a dedicated, digest-addressed
prerelease. Set `BUNDLE_SHA256` to the approved digest. Keep the signer keys and
any capture inputs out of the release.

```sh
gh release create "staging-replay-$BUNDLE_SHA256" \
  "$APPROVED_DIR/bundle.json" "$APPROVED_DIR/review.json" \
  "$APPROVED_DIR/perfeng.sig" "$APPROVED_DIR/argus.sig" "$APPROVED_DIR/argus-catalog" \
  --repo stanimirivanov/release-verification --target main --prerelease --latest=false \
  --title "Approved staging replay $BUNDLE_SHA256" --notes "Approved Perfeng staging replay."
```

Dispatch **Consumer staging replay** on `main` with the approved bundle
SHA-256. The workflow fetches the corresponding release assets, loads the
trusted public keys from the environment, verifies both signatures, and runs
all four offline cases. The `consumer-staging-result` artifact records replay
status and signer identities. A new bundle digest needs a new signed review
and prerelease.

Other consumer CI systems can use the same entry point on a Linux host with
Docker, Go's built `rv` executable, OpenSSH and `jq`. Provide the trusted
allowed-signers file separately, and ensure the pinned runner is executable.

```sh
scripts/consumer-staging.sh "$ARTIFACT_DIR" "$APPROVED_SHA256" "$TRUSTED_SIGNERS" \
  "$REPLAY_REPORT" "$RV"
```
