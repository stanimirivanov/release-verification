# Consumer registration for provider PR discovery

A registration declares a supported consumer obligation before any runner connects. The first provider–consumer pair is open. The names below are synthetic. Build the CLI with `go build -o rv ./cmd/rv`.

## Consumer preview and publication

Consumer CI reads the reviewed JSON document as bytes. Use a stable ID within the owner and consumer repository. Pin the consumer and assertion by full lowercase Git object ID or SHA-256. Omit `capability` to register against every change to the provider on this target.

```json
{
  "id": "listing",
  "owner": "sample-team",
  "consumer": "example/consumer",
  "consumerRevision": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
  "provider": "example/provider",
  "target": "integration",
  "assertion": "the listing includes all expected items",
  "assertionRevision": "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
  "runner": "consumer-listing-ci",
  "disclosure": {"audience": ["provider-team"], "fields": ["outcome"]}
}
```

Preview CI can inspect a proposal with `rv registration preview < registration.json`. This operation reads only stdin. The designated publisher reads the file from the approved immutable checkout and signs the exact bytes, including the final newline. Restrict the private key to that protected job. The signature attests the publisher's approval. The registry does not query the consumer's code-review system.

```sh
ssh-keygen -Y sign -f "$PUBLISHER_KEY" -n rv-registration-v1 < registration.json > registration.sig
jq -n --rawfile document registration.json --rawfile signature registration.sig \
  '{document:$document, signature:$signature}' | ssh -T rv-publish > receipt.json
```

## Registry operator

Run the CLI on a trusted host with OpenSSH signing support and a local filesystem supporting flock and atomic rename (for example, Linux). Provision an operator-controlled allowed-signers file. Each entry contains the exact principal `<owner>/<consumer repository>` and its public key, for example `sample-team/example/consumer ssh-ed25519 AAAA…`. Separate roles by keeping the store, signer policy and executable outside user-modifiable checkouts.

In this example, the SSH alias `rv-publish` connects to a restricted account or key with the forced command below. The registry account needs write access to the store. Give CI access only to its fixed command, without shell, forwarding or arbitrary argument access. The same commands can run locally on the registry host when exercising the integration.

```sh
/opt/rv registration publish --store /var/lib/rv --signers /etc/rv/allowed_signers
```

A successful receipt identifies the registration and the SHA-256 of the approved document. Validation or signature errors exit nonzero, emit no receipt and leave the previous publication active. Keep the store between jobs. This slice accepts replacement from the scoped signer. Predecessor checks and retirement are tracked in issue #19.

## Provider PR discovery

Configure a read-only forced command bound to the authorized provider and target. For example, the `rv-discover` alias below invokes `/opt/rv registration discover --store /var/lib/rv --provider example/provider --target integration` on the same registry. A simple deployment runs both forced commands as the registry account under separate restricted SSH keys. The provider key can invoke only its fixed discovery command.

```sh
jq '{number, head: .pull_request.head.sha}' "$GITHUB_EVENT_PATH" |
  ssh -T rv-discover > registration-snapshot.json
```

Pass an optional `capability` in the PR request when the changed capability is known. Without it, discovery includes every registration for that provider and target. With it, discovery includes whole-provider registrations and matching scoped registrations.

Retain the complete snapshot as a PR artifact. It includes the PR number and head, scope, registration receipts in stable order, declared runner and disclosure scope, and each obligation's evidence status. Its revision is the SHA-256 of the compact Go JSON snapshot before adding the revision field. A matching obligation starts unverified. An empty population reports unknown impact. Later publications can change fresh discovery while an earlier artifact keeps the population it assessed.

Run `scripts/check-registration.sh` from the repository root for the isolated acceptance checks. It uses Go, Git, OpenSSH, jq and GNU sha256sum.
