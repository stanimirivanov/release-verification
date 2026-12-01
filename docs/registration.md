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

### Protected Microcks publisher

Keep the approved bytes at `benchmark/microcks-registration.json` in an immutable commit on `main`. The publisher is scoped to the Release Verification `openapi-pagination` registration for `microcks/microcks` and the `microcks-native-pagination` target.

Configure the `registration-publisher` GitHub environment to allow only the `main` branch, require the Release Verification owner as a reviewer, prevent self-review, and disable administrative bypass. Store the dedicated Ed25519 signing key as the environment secret `RV_REGISTRATION_SIGNING_KEY`. The workflow checks it against the pinned [publisher public key](../benchmark/microcks-registration-publisher.pub). Give the registry operator the public key fingerprint through the established trust channel. The registry operator decides when to trust the key for the `stanimirivanov/stanimirivanov/release-verification` principal.

The initial proposal pins the Linux AMD64 runner at the [reviewed #56 source](https://github.com/stanimirivanov/release-verification/tree/4e447ecc8e7c51dcf752a655ff10eef2797b2d8c). Reproduce the pinned executable from that checkout with the Go version in its `go.mod` and the following build command.

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -buildvcs=false \
  -o microcks-benchmark-runner ./cmd/microcks-benchmark-runner
sha256sum microcks-benchmark-runner
```

```sh
gh workflow run registration-publisher.yml --repo stanimirivanov/release-verification --ref main \
  -f revision="$REVIEWED_COMMIT" -f document_sha256="$REVIEWED_DOCUMENT_SHA256"
```

The request dispatches a separate run as GitHub Actions so the owner can review it with self-review blocked. Approve the `registration-publisher` environment job after checking the linked publisher workflow revision, registration commit, exact document digest, and preview. Download `signed-microcks-registration` from that run and give the registry operator the envelope and immutable run reference. The operator publishes it through the normal registry entry point and retains the receipt. Before starting a natural control, review the eligibility snapshot from trusted discovery. [GitHub environment protection](https://docs.github.com/en/actions/how-tos/deploy/configure-and-manage-deployments/manage-environments)

## Registry operator

Run the CLI on a trusted host with OpenSSH signing support and a local filesystem supporting flock and atomic rename (for example, Linux). Provision an operator-controlled allowed-signers file. Each entry contains the exact principal `<owner>/<consumer repository>` and its public key, for example `sample-team/example/consumer ssh-ed25519 AAAA…`. Separate roles by keeping the store, signer policy and executable outside user-modifiable checkouts.

In this example, the SSH alias `rv-publish` connects to a restricted account or key with the forced command below. The registry account needs write access to the store. Give CI access only to its fixed command, without shell, forwarding or arbitrary argument access. The same commands can run locally on the registry host when exercising the integration.

```sh
/opt/rv registration publish --store /var/lib/rv --signers /etc/rv/allowed_signers
```

A successful receipt identifies the registration and the SHA-256 of the approved document. Validation or signature errors exit nonzero, emit no receipt and leave the previous publication active. Keep the store between jobs. A bare registration creates an obligation. To replace a registration, publish a change naming its acknowledged predecessor.

## Update, retire and restore

Keep the signed document and its receipt. Use the same preview, signature and publication commands for a change set. For example, prepare a retirement document from the original receipt:

```sh
jq '{changes: [{registration, predecessor: .registrationRevision, retire: true}]}' receipt.json > retire.json
```

A change set returns a publication revision and a receipt per member in input order. All members share the SHA-256 of the signed document. Identify each registration by its original owner, consumer repository and stable ID. Each existing identity requires its own current predecessor, including a retired one. Omit the predecessor only when creating an identity. A stale predecessor returns the current revision on stderr. Reconcile and approve a new document before retrying a conflicting edit.

Retirement keeps the head and its full registration in history and removes the obligation from discovery. To restore the original behavior, sign a **new** change naming the retirement revision:

```sh
jq '{changes: [.changes[0] | {registration, predecessor: .registrationRevision}]}' retired-receipt.json > restore.json
```

An exact redelivery by an authorized signer returns its original receipt even after subsequent changes. It leaves the current population unchanged. For a split, place the retirement and the two new registrations in one `changes` array. Use one owner, one entry per identity, and a signing key authorized for every included consumer repository. If any member fails, publication has no effect. All successfully validated members become visible in one index replacement.

### Manual ownership handoff

1. Keep the current check active. Record the outgoing owner's proposal against its exact current revision. If the team has dissolved, retain the service-ownership authority's dated succession attestation naming the successor in place of outgoing approval. During an unresolved handoff keep valid observations and mark a missing runner result unverified. A release exception grants no authority to retire the registration.
2. Prepare a single-change document. Set `originalOwner` on the change to the registration's founding owner, `predecessor` to the current revision, and `registration.owner` and `registration.runner` to their incoming values. Keep the consumer repository, ID, assertion, disclosure scope and other registration fields unchanged. The incoming team accepts the exact document, designates its publisher and runner, and signs it.
3. The registry operator checks the two approvals (or attestation and incoming acceptance), records the signed document digest with the decision, and binds the incoming key to both its normal scoped principal and the literal principal `handoff/<document-sha256>` in the allowed-signers file. Use the SHA-256 of the exact document bytes. Restrict this grant to that digest. Submit the signed envelope normally. A changed head requires renewed review of the new document.
4. Check discovery against the receipt. Remove the one-document grant after acknowledgment. Future edits from the successor keep the same `originalOwner`. Keep the dated approval record with the operator's handoff records. Earlier reports and receipts retain their original owner. Historical capture permissions remain under their existing controls.

### Existing registries

Back up the index before upgrading all registry commands together. The new reader accepts the previous current-only index, seeds history with its receipts, and writes the new history format on the next accepted change. Older superseded receipts were never stored by the previous version. Use retained CI artifacts for those earlier reports. The old binary cannot read the upgraded index. A rollback requires the matching backup and reconciliation of any publications accepted since the backup.

## Provider PR discovery

Configure a read-only forced command bound to the authorized provider and target. For example, the `rv-discover` alias below invokes `/opt/rv registration discover --store /var/lib/rv --provider example/provider --target integration` on the same registry. A simple deployment runs both forced commands as the registry account under separate restricted SSH keys. The provider key can invoke only its fixed discovery command.

```sh
jq '{number, head: .pull_request.head.sha}' "$GITHUB_EVENT_PATH" |
  ssh -T rv-discover > registration-snapshot.json
```

Pass an optional `capability` in the PR request when the changed capability is known. Without it, discovery includes every registration for that provider and target. With it, discovery includes whole-provider registrations and matching scoped registrations.

Retain the complete snapshot as a PR artifact. It includes the PR number and head, scope, registration receipts in stable order, declared runner and disclosure scope, and each obligation's evidence status. Its revision is the SHA-256 of the compact Go JSON snapshot before adding the revision field. A matching obligation starts unverified. An empty population reports unknown impact. Later publications can change fresh discovery while an earlier artifact keeps the population it assessed.

Run `scripts/check-registration.sh` from the repository root for the isolated acceptance checks. It uses Go, Git, OpenSSH, jq and GNU sha256sum.

## Request a live comparison

Provider CI takes the PR number, base SHA and head SHA from the event. Its trusted build workflow supplies the SHA-256 of the artifact produced for each source revision. Build provenance is supplied by that workflow. The consumer runner independently reports which artifacts it actually exercised.

Configure a fixed operator entry point, following the discovery example:

```sh
/opt/rv live --store /var/lib/rv --provider example/provider --target integration \
  --routes /etc/rv/runner-routes.json --evidence /var/lib/rv-live
```

Supply this JSON on stdin. Replace the example revisions and digests with actual lowercase hex values. Use the founding owner, consumer repository and ID for the registration identity.

```json
{
  "pullRequest": {"number": 42, "head": "<candidate commit>"},
  "base": "<PR base commit>",
  "baselineSHA256": "<base artifact digest>",
  "candidateSHA256": "<head artifact digest>",
  "registrationIdentity": "sample-team/example/consumer/listing"
}
```

The command pins the active registration and discovery population for this PR. Its JSON report contains the resulting request identity, observed attempts, finding and any evidence gap. A completed comparison can contain a failed assertion. CLI success means a report was produced. Malformed requests and out-of-scope registrations exit nonzero. An unavailable runner is recorded as a transport issue.

### Consumer-owned execution

The operator configures a route for the exact current owner, consumer repository and registered runner. For example, this route sends the request over a preconfigured authenticated SSH alias to a consumer-controlled forced command. Paths, commands and SSH options are supplied by the operator.

```json
[{"owner":"sample-team","consumer":"example/consumer","runner":"consumer-listing-ci",
  "command":["/usr/bin/ssh","-T","consumer-listing-runner"]}]
```

The request on the runner's stdin includes the signed registration receipt, both provider pins and the request ID. The runner retains its own fixtures and credentials. It executes the same registered assertion and consumer revision against each build, establishing its declared starting conditions independently. It returns a JSON object with an `attempts` array on stdout. Each attempt supplies:

| Field | Meaning |
| --- | --- |
| `producer`, `attemptID`, `requestID` | Registered runner identity, producer-assigned execution ID, and originating request. Redelivery preserves all three. Each new execution gets a new attempt ID. |
| `side`, `mode`, `providerSHA256` | Baseline or candidate, execution mode `live`, and observed artifact digest. |
| `consumerRevision`, `assertionRevision` | Identities of the client and assertion actually exercised. |
| `configuration`, `startingConditions` | String maps recording effective scenario settings and the established starting state. An empty configuration declares no relevant settings. A completed attempt needs explicit starting-state evidence. |
| `outcome`, `output` | Owner-evaluated `passed` or `failed` with an observed JSON value. Use `interrupted` with null output when execution stopped before an assertion observation. |

Return every attempt, including interruptions and earlier completed retries. Emit only observations authorized for this handoff. Keep the evidence directory and raw report within their permitted audience. A provider-facing summary and web detail are tracked in #21.

The receiver retains complete deliveries per pinned request. Identical forwarded attempts count once. Conflicting identities, inconsistent completed retries, mismatched pins and incomparable settings or starting states leave impact unresolved. An interrupted attempt can be followed by a usable retry. Two completed observations distinguish a newly exposed failure, a baseline failure, recovery and two passes. An unsuccessful runner transport supplies no new observation; previously recorded evidence stays available, with the transport issue reported separately.

### Pagination acceptance case

Run `scripts/check-registered-live.sh` to publish three synthetic registrations and exercise the runner through the normal CLI. Set `RV_LIVE_REPORT_DIR` to an absolute directory to retain the three reports. The provider workflow includes these synthetic reports under `registered-live` in its evidence artifact.

The example adapter pins the consumer executable and its own assertion-bearing executable by digest, starts a fresh catalog process for each side and evaluates the M1 item-B expectation. It executes only the locally built M1 fixtures. The first independent provider–consumer pair remains open.

## Publish the provider PR summary and web detail

Run the following pipeline in the trusted provider publisher on each PR assessment. Supply the live comparison request without `registrationIdentity`. The coordinator pins the entire population once, dispatches its checks, then emits a new audience-filtered view whenever a result arrives. Pending checks remain in the population. A runner that finishes without a comparable pair becomes unverified. Counts cover distinct disclosed consumer revisions. For a revision with several checks, the summary gives precedence to a newly exposed failure, baseline failure, unverified, pending, recovery and pass in that order. The detail retains each disclosed check. An empty registry reports unknown impact.

```sh
set -o pipefail
rv assess --store /var/lib/rv --provider "$PROVIDER_REPO" --target integration \
  --routes /etc/rv/runner-routes.json --evidence /var/lib/rv-live < pr.json |
  scripts/publish-provider-assessment.sh "$PROVIDER_REPO" "$PR_NUMBER" "$HEAD_SHA"
```

The GitHub publisher posts a summary comment on the named provider PR and edits that comment as evidence arrives. It creates a Markdown detail page for each revision in the same repository. GitHub renders the page at a commit permalink. The reserved branch `rv-assessments/pr-<number>` keeps those commits reachable. Each commit tree contains the disclosed page and any authorized replay reference. Subsequent invocations reuse the publisher’s summary for the same provider PR and target. Detail for late evidence is archived even after the PR has advanced.

Use a trusted version of the publisher, reviewed CI build receipts and an authenticated channel from the registry coordinator. The publisher needs repository contents and PR comment write permissions. Keep its credential on the publishing side of the pipe, separate from consumer runners. Share a persistent, flock-capable publisher directory across invocations (set `RV_PUBLISH_STATE_DIR`). Each page update takes a short per-PR lock. The adapter reads the actual GitHub head and the generation and progress recorded in the existing comment before moving its link. Configure `RV_PUBLISHER_LOGIN` for GitHub App tokens that cannot call the authenticated-user endpoint. Branch updates are fast-forward only. A read-only fork build can supply evidence through a trusted handoff.

### Follow an open PR

Keep one trusted request file per open PR and target. At each head change, provider CI writes the new PR event and build receipts to a temporary file and atomically renames it over the request file. For event-by-event intake, CI can also submit each pinned request directly with the one-shot command. The watcher samples the current file once per second and replays intervening registry acknowledgments in order while the candidate inputs remain unchanged.

```sh
set -o pipefail
rv assess --follow "$PR_REQUEST_FILE" --store /var/lib/rv --provider "$PROVIDER_REPO" \
  --target integration --routes /etc/rv/runner-routes.json --evidence /var/lib/rv-live |
  scripts/publish-provider-assessment.sh "$PROVIDER_REPO" "$PR_NUMBER"
```

Remove the request file when the PR closes. In-flight runs drain and retain their detail. Keep the evidence directory persistent and shared by coordinators for that PR. It holds each generation's immutable input and population, original attempt references and final publication. Replaying a completed admission returns its final report. A newly acknowledged in-scope registration gets a new generation even on the same head. Retrying an accepted publication leaves the registry cursor unchanged.

The publisher archives each disclosed page at its own commit permalink before deciding whether to update the PR comment. A matching head and a newer generation (or later progress in the same generation) can advance the comment. The publisher receipt labels late evidence `historical` and an already-current page `unchanged`. The comment carries its ordering metadata so recovery after an interrupted edit cannot move it backward. Back up coordinator and publisher state together. Pre-upgrade comments and detail permalinks remain historical.

### Reuse a qualifying pair

A trusted request may pin the observable scenario for every check with `scenario` or override it per registration using `scenarios` keyed by registration identity. For example, the M1 owner can declare:

```json
{"configuration":{"category":"selected"},"startingConditions":{"seed":"A=other,B=selected","reset":"fresh catalog process"}}
```

Across a population change the coordinator can reuse a completed pair from the preceding generation when the PR, source and artifact pins, registration receipt, runner and declared scenario still match. It rechecks the original attempt ledger, including conflicts, and compares the observed configuration and starting conditions to the declaration. Reused evidence retains the original request and attempt IDs. With revision disclosure, the detail names its source population. Without an explicit scenario, or when either build or the obligation changes, the runner executes the pair again. This slice reuses complete pairs.

### What each viewer can see

A PR and its linked page have the readership of the entire provider repository. The registration must explicitly grant that audience (for example, `github:example/provider`) and the `outcome` field before either surface shows a row or counts it. Use this grant on a public repository only for information approved for public disclosure. A narrower team grant stays private.

| Disclosure field | Published information |
| --- | --- |
| `outcome` | Finding, execution status and explanation of missing evidence |
| `consumer`, `owner`, `assertion` | Consumer repository, accountable owner and expected behavior, respectively |
| `revisions` | Pinned registration, consumer and assertion revisions |
| `output.<key>` | The named observed output field on each side, limited to scalars or arrays of scalars |

The existing pagination field names `itemIDs` and `requestedCursors` are also accepted as exact output grants. Repository scope, provider build identities, assessment revision and population revision identify the report itself. Both surfaces read the same projection. Raw attempt IDs, configuration, captures and runner payloads stay in private storage. The publisher never uploads the private evidence directory. The provider CI pilot exercises this path with synthetic registrations and holds the third runner until the confirmed break and passing control are visible.

### Replay the published pagination finding

The M1 pagination adapter accepts an optional `paginationReplay` attachment in the trusted
`rv assess` request. The adapter checks the pinned registration revision, consumer binary,
both provider artifacts, live outputs and seeded scenario before attaching the pin to the
original Storefront finding. An invalid or absent attachment leaves the live comparison
available. The provider workflow shows how to derive the attachment from the verified case
and the replay upload receipt in `scripts/check-published-pagination.sh`.

For the provider repository audience, the registration must allow both `outcome` and
`replay` to show the replay reference. The latter authorizes disclosure of the locator and
pins. GitHub enforces artifact access separately. Put the replay artifact in a repository
whose readership is approved for the sanitized fixture and its case file. The replay
artifact contains those two files. No raw attempts or captures are embedded in the web detail.

Follow the **Consumer CI input** link from the assessment detail to see the pinned runner
revision. Dispatch **Consumer pagination replay** with the commit-pinned `assessment.md`
URL as `assessment_detail` and select a ref at that runner revision. The CI token needs
contents read on the detail repository and Actions read on the artifact repository. For a
manual cross-repository replay, configure an appropriately scoped `REPLAY_READ_TOKEN` in
the consumer repository. The pilot also exercises the reusable workflow with the assessment
artifact from the same provider run.

The consumer entry point verifies artifact identity and both SHA-256 pins before executing
the shared assertion against two fresh Microcks instances. It reports replay agreement,
the outcomes of individual consumer assertions, and provider conformance separately.
Replay never starts either live provider and reports provider conformance as unevaluated.
An unavailable bundle, failed import or disagreement yields an incomplete replay report
linked to the original assessment. The live finding remains on its original report.

### Replay a case owned by a registered consumer

A trusted assessment request can attach `replayCase` with
`registrationRevision`, `baselineSHA256`, `candidateSHA256`, and a
`reference`. The reference identifies the GitHub `repository` and immutable
`commit` that contain a data-only `replay-case.json`, along with its
`bundleSHA256`, `runnerSHA256`, and `observationsSHA256`. The observation
digest is SHA-256 over compact JSON with sorted object keys for the paired
`baseline` and `candidate` objects. Each contains `outcome` and `output`.
Release Verification checks the build and registration pins, verifies that the
replay runner digest equals the registered assertion revision, and compares
the digest with both completed live observations. The `outcome` and `replay`
grants independently govern the finding and its reference. GitHub enforces
read access to the case repository independently of the detail repository.

The authorized consumer builds its reviewed runner and uses the assessment
permalink to run from its own CI:

```sh
scripts/consumer-replay-case.sh "$ASSESSMENT_DETAIL" "$APPROVED_RUNNER" "$OUT" "$RV"
```

The consumer supplies the executable locally. Release Verification checks its
digest and invokes it with `--replay`, passes the case bytes on stdin, and
expects the paired observations on stdout. The runner owns fixture playback and
the assertion. Keep the provider offline for this mode and require a passing
control in the case. The replay result identifies the live assessment and
records agreement separately from provider conformance. An invalid case or
unavailable runner leaves an incomplete replay result. Disagreement leaves the
original finding and its immutable detail available.

The pagination demo's existing Microcks entry points still use
`paginationReplay`. The independent catalog pilot uses the generic contract
and Argus's closed HTTP replay transport. It builds and runs a disposable
Perfeng catalog handler for each live side. No product-specific assertion is
needed in Release Verification for a newly registered consumer.
