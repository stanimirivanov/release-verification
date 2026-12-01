# Release Verification

Release Verification is a proposed Go platform that shows which registered consumers a provider change breaks. It compares real consumer outcomes across provider builds and uses Microcks to package the behavior for local and CI replay.

Start with the [project proposal](docs/proposal.md) and [implementation plan](docs/roadmap/milestones.md). The first milestone follows a pagination change that makes one catalog client silently omit an item while another continues to return it.

The [documentation map](docs/README.md) covers architecture, terminology and decisions. See [contributing](CONTRIBUTING.md) for the project workflow.

See [consumer registration](docs/registration.md) to publish a reviewed obligation and discover it for a provider PR. The [provider report](docs/registration.md#publish-the-provider-pr-summary-and-web-detail) shows confirmed consumer impact while other checks are still running.
The [M4 benchmark archive](docs/benchmark-archive.md) qualifies the full paired-control population and records the chronological split.
The [natural benchmark intake](docs/benchmark-intake.md) reconciles consecutive provider revisions and prepares the restricted freeze inputs.
The [M4 benchmark comparison](docs/benchmark-comparison.md) freezes the calibration schedules and regenerates the held-out scorecard.

## Verify the pilot providers

With Go 1.27.4 and a running Docker engine, run the following from the repository root. Use an empty evidence directory for each run.

```sh
RV_EVIDENCE_DIR="$(mktemp -d)"
export RV_EVIDENCE_DIR
go vet ./...
go test -count=1 ./...
```

The suite builds distinct catalog binaries, walks each live HTTP sequence, and starts a fresh Microcks 1.16.0 instance for each build. Both use the same [OpenAPI contract](pilot/catalog.openapi.yaml). The reference client filters for the selected category and follows the returned cursor even when a page is empty. A separate malformed endpoint exercises the schema failure path.

Each provider evidence file contains the provider binary and contract SHA-256 values, the pinned Microcks image, the actual HTTP exchanges and the Microcks result. The baseline file also contains the malformed control result. GitHub Actions includes both files in the `catalog-provider-evidence` artifact.

## Compare live consumer outcomes

Run `go test -count=1 ./pilot -run '^TestLiveConsumerImpact$'` for the six live HTTP checks. Set `RV_EVIDENCE_DIR` as above to keep `live-consumers.json`. The existing CI artifact includes this report.

Each pair uses one consumer binary, a fresh provider process for each attempt, and the same expected item IDs (`["B"]`). The report retains all three consumer revisions, provider and consumer binary digests, item IDs, and requested cursors in order. An empty cursor string denotes the initial request. A consumer that exits unsuccessfully produces incomplete evidence.

## Package and replay provider captures

Use the `baseline.json` and `candidate.json` files from the provider conformance run. Their exchanges include a JSON `body`. The exact comparison evidence uses `bodyBase64` to preserve the original HTTP response bytes and serves as a record of what the producer read. The command prints the path of the archive, named for the SHA-256 of its compressed bytes.

```sh
go run ./cmd/package-catalog -evidence "$RV_EVIDENCE_DIR" -out "$RV_EVIDENCE_DIR"
```

The archive contains the shared OpenAPI contract, separate baseline and candidate HAR files, Microcks dispatch metadata, and a versioned manifest. Packaging validates each original body against the contract before selecting the item IDs, optional continuation cursor, and synthetic scan count. It substitutes `page-1` for the continuation cursor in the response and following request. The canonical host, entry timestamps and archive headers make the output reproducible.

The v2 manifest identifies the scenario and pins the contract, provider binaries, sanitized source exchanges and HAR assignments by SHA-256. The sanitized source files retain the full allowed response before reduction. Before importing, replay checks that both HARs derive byte-for-byte from their assigned sanitized sources using the same allowed field deletions. The broken-import control uses a historical v1 manifest to exercise Microcks’ own import failure path.

For each variant, start a fresh Microcks instance, import `catalog.openapi.yaml` as the primary artifact, then import that variant's HAR and finally `replay-metadata.yaml` as secondary artifacts. Applying the dispatcher last restricts responses to that capture. Run `go test -count=1 -v ./pilot -run '^TestPackagedReplay$'` to exercise this sequence with the live providers offline during replay. With `RV_EVIDENCE_DIR` set, the test retains the verified archive.

## Reduce the consumer replay fixture

Run `go run ./cmd/rv compare --out evidence/run-1` with Docker running. The output directory receives the original and reduced archives and `consumer-reduction.json`. Check the report's `status` for the current attempt. A failed comparison exits nonzero and leaves an `incomplete` report with the failure `stage` and the live observations and replay trials completed before it failed. A new comparison clears the previous `pagination-case.json`, `summary.md` and any `shared-regression.json` before starting the runner. Compare and replay serialize writes to the same output directory and publish an incomplete report before the runner starts. A successful comparison publishes the new case and summary.

The test records the three consumer binaries against both live builds, waits for every provider process to exit, then runs the same binaries against fresh Microcks endpoints for each proposed fixture. It first compares every field in the sanitized responses, including the scan count, with only the documented cursor substitution. A reduction trial must produce schema-valid pages and match all six live item lists and ordered cursor requests. The report records each trial’s digest and verdict alongside the live findings.

The pilot tries two field deletions. Removing the optional synthetic scan count preserves the failure and controls. Removing the continuation cursor leaves the first page schema-valid but prevents Export and corrected Storefront from reaching item B. The reducer records that trial as unverified and retains the last verified bundle.

## Run the shared pagination regression

Provider CI runs three fresh live matrices and their Microcks replays. It generates `pagination-case.json` from each accepted reduction. The case pins the fixture digest, runner revision, consumer binaries and live assertions. The provider and consumer workflows both execute it with `rv replay`. A verified replay can contain a failing consumer assertion. If a replay page violates the schema, the overall replay is incomplete. A consumer that finished on earlier valid pages retains its reproduction result. For the original Storefront, the expected IDs are `["B"]` and the candidate returns `[]`.

Download the provider run’s `catalog-provider-evidence` artifact under `evidence/`. Check out the exact `runnerRevision` in `pagination-case.json` and use the case’s `bundleSHA256`. This also applies to historical v1 archives. Use the original Go build environment to reproduce the pinned client binaries. From the repository root, run:

```sh
go run ./cmd/rv replay --bundle "evidence/run-3/$SHA256.tar.gz" --sha256 "$SHA256" --out replay-result
```

Replay starts isolated Microcks containers and rebuilds the three pinned clients. It requires Docker and the producer’s Go build environment. The JSON verdict in `replay-result/shared-regression.json` records each simulated outcome. A digest mismatch, failed import, missing output or disagreement produces incomplete evidence and a nonzero exit. The report retains completed replay cells, and schema diagnostics include the simulated variant, one-based page number and cursor. Each row has a `liveFinding` and a `reproduction` status per variant. The row's `finding` remains `incomplete` when either side cannot be reproduced.

The provider artifact retains the per-run live and replay evidence and reduced archives. Each producer run saves the exact synthetic source exchanges in `captures/<raw-sha256>.json`. Its `captureProvenanceIndex` in `consumer-reduction.json` names the index under `capture-provenance/<original-bundle-sha256>/<index-sha256>.json`. The index links raw files to the sanitized source digests. Reusing an output directory can advance `capture-provenance.json` to the latest index while earlier digest-addressed indices and captures remain available. The consumer replay artifact contains the sanitized archive and case only.

When the current reader examines a valid v1 bundle, `replay.captureProvenance` records `historical raw capture unavailable`. A runner revision mismatch still produces an incomplete result before building the clients or starting Microcks. Use the archived case and bundle with the original pinned checkout to execute that replay.

A standalone comparison's `summary.md` contains a replay command for its output directory. Run it from the repository root at the recorded runner revision. For an independent Actions rerun, dispatch **Consumer pagination replay** at the producer revision with its run ID, artifact ID and reduced bundle SHA-256. The provider workflow also calls this consumer workflow automatically after uploading the artifact.

## Capture the Perfeng staging single-page control

Use Linux, Python 3.11 or newer, and `mitmdump` 12.3.1 on `PATH`. Build these
binaries from the staging-capable Perfeng and Argus revisions using each
checkout's Go version. Use absolute paths for the binaries and the seed.
[Mitmproxy installation](https://docs.mitmproxy.org/stable/overview/installation/)

```sh
# In the Perfeng checkout
CGO_ENABLED=0 go test -c -trimpath -buildvcs=false -o "$PERFENG_TEST" ./internal/httpapi
export PERFENG_SEED="$PWD/internal/contract/snapshot/examples/performance-catalog/pages.json"

# In the Argus checkout
CGO_ENABLED=0 go build -trimpath -buildvcs=false -o "$ARGUS_PILOT" ./cmd/performance-catalog-pilot

# In the Release Verification checkout
python3 -B scripts/perf_staging_capture.py --provider "$PERFENG_TEST" \
  --reader "$ARGUS_PILOT" --seed "$PERFENG_SEED" --out evidence/staging-single
```

Set `PERFENG_TEST` and `ARGUS_PILOT` to the desired executable paths before
building, and create the `evidence` parent directory before capturing. The
recorder starts one disposable Perfeng test process and one loopback reverse
proxy. It copies the supplied executables to a private working directory and
records the digests of the copies it runs. The seed is supplied through an
anonymous memory-backed file so provider startup stays bounded. Perfeng
generates the snapshot when Argus makes the first request. This fixture uses
the Perfeng catalog HTTP handler and a synthetic read-only principal with
disposable in-memory state. Deployed identity and registry integration are
outside this qualification. The proxy forwards only the scoped read-only
principal's initial catalog GET, with no query or request body. It passes the
staging response to the real Argus reader unchanged and projects a copy in
memory against the pinned synthetic seed. [Pre-persistence sanitization decision](docs/adr/0004-sanitize-staging-captures-before-persistence.md)

Argus verifies the sanitized body with the same assertion and the same two
clock readings. The output directory appears after both observations pass and
their results agree. It contains:

- `catalog.har`, the one HAR 1.2 exchange with the canonical origin and only
  the response content type. The JSON body keeps the scoped synthetic items in
  order, their integrity digest and the original snapshot window. The
  short-lived snapshot ID becomes the fixture alias `staging-catalog`.
- `traversal.json`, the traversal UUID, Perfeng binary SHA-256, Argus reader
  and assertion binary SHA-256, HAR SHA-256, snapshot window and Argus observation.
  `validationTimes` holds the actual catalog validation time followed by the
  final freshness check time, both in UTC and at the precision observed by Argus.

A refusal, missing exchange, stale snapshot or disagreement exits nonzero and
leaves no capture directory. The provider and recorder process groups are
stopped at the end of each run, including failed or interrupted runs. The
working directory and its executable copies and proxy configuration are
removed. Raw flow dumps and request-level logs are disabled for the recorder.

Run the local qualification with the same binaries. It checks the real
passing traversal and the sanitized working files and exports for synthetic
markers. A second seed adds an unapproved display name that Perfeng includes in
the catalog digest. The live reader passes and the same assertion rejects the
sanitized copy, leaving no capture.

```sh
RV_STAGING_PROVIDER="$PERFENG_TEST" RV_STAGING_READER="$ARGUS_PILOT" \
  RV_STAGING_SEED="$PERFENG_SEED" \
  python3 -B -m unittest discover -s scripts -p 'test_perf_staging_capture.py' -v
```

## Replay the single-page staging capture after expiry

Use the exact Argus executable pinned in the capture's `readerRevision`. For
fresh captures, build a pilot that supports `--staging-replay-endpoint` and
capture the traversal as above. The capture command stops and reaps the
disposable Perfeng and recorder processes before it returns. Use a local Linux
Docker daemon and wait until the original `snapshot.validUntil` recorded in
`traversal.json` has passed.

```sh
go run ./cmd/rv package-staging --capture evidence/staging-single \
  --out evidence/staging-bundle.json
sha256sum evidence/staging-bundle.json
go run ./cmd/rv replay-staging --bundle evidence/staging-bundle.json \
  --sha256 "$EXPECTED_BUNDLE_SHA256" --runner "$ARGUS_PILOT" \
  --out evidence/staging-replay.json
```

Set `EXPECTED_BUNDLE_SHA256` to the recorded bundle digest. The deterministic
bundle preserves the sanitized HAR byte-for-byte, binds its SHA-256 to the
traversal and records the exact GET route and empty query. The importer
checks the recorder's HAR envelope and the reviewed synthetic single-page
fixture. It verifies the original generation and expiry timestamps against
the traversal and validates the ordering of both clock readings.

Replay imports the fixture and its explicit dispatcher into the pinned
Microcks image on a fresh internal Docker network. Release Verification checks
that Microcks rejects unknown cursors, extra query parameters and other methods
and paths. It probes the pinned runner's help once to select its replay protocol.
If the runner supports `--staging-replay-endpoint`, Argus requests the response
through a loopback relay. Release Verification checks the body from Microcks
byte-for-byte against the HAR before forwarding it. An earlier runner that
advertises only `--staging-verify` receives the verified Microcks JSON body
and the recorded clock readings in its standard-input fixture. Both protocols
execute the pinned reader and assertion with the original clock readings.
A failed attempt keeps its selected protocol.

The report records the protocol, replay start time, original snapshot window,
clock readings, exact Microcks body digest and Argus observation. Captures with
a recorded observation use `full-observation` agreement, which compares the
outcome and the observation digest. Earlier captures with only the recorded
outcome use `outcome` agreement. A completed assertion that differs from live
evidence records `replayAgreement: "disagreed"`. Identity, import and interrupted
replay errors leave verification incomplete. On SIGINT or SIGTERM, replay
cancels the active work, runs bounded cleanup and writes the final report.

Run the Go qualification using the stopped capture and its runner:

```sh
RV_STAGING_CAPTURE="$PWD/evidence/staging-single" RV_STAGING_READER="$ARGUS_PILOT" \
  go test -count=1 -v ./cmd/rv -run '^TestStaging'
```

Set `RV_STAGING_PROTOCOL=verified-microcks-body` when qualifying an earlier
capture with its original runner.

## Capture the Perfeng staging pagination comparison

Use the Perfeng and Argus revisions that support the three-page staging pilot.
With the same environment and seed as the single-page run, build both Perfeng
test executables from the same checkout. The candidate build tag enables the
early stop for the staging comparison. Set `PERFENG_BASELINE` and
`PERFENG_CANDIDATE` to distinct absolute output paths before building.

```sh
# In the Perfeng checkout
CGO_ENABLED=0 go test -c -trimpath -buildvcs=false -o "$PERFENG_BASELINE" ./internal/httpapi
CGO_ENABLED=0 go test -c -trimpath -buildvcs=false -tags rv_catalog_truncated \
  -o "$PERFENG_CANDIDATE" ./internal/httpapi

# In the Release Verification checkout
python3 -B scripts/perf_staging_capture.py --baseline-provider "$PERFENG_BASELINE" \
  --candidate-provider "$PERFENG_CANDIDATE" --reader "$ARGUS_PILOT" \
  --seed "$PERFENG_SEED" --out evidence/staging-comparison
```

Each traversal runs a fresh Perfeng process and starts with a new snapshot for
the same read-only principal. Both multi-page attempts use 208 authorized
resources. Argus accepts the three baseline pages and resolves the checkout
smoke profile and its approved baseline on page three. The candidate terminates
on page two and retains the original three-page claim. Argus rejects the
incomplete snapshot without returning a partial catalog. Both builds pass the
eight-resource single-page control.

The output directory appears after all four observations agree with the
Argus verification of their sanitized exchanges. The `baseline`, `candidate`,
`baseline-control`, and `candidate-control` subdirectories each contain
`catalog.har` and `traversal.json`. The initial request has no query. Each
live continuation follows the opaque cursor from the previous response. The
sanitized exchanges use the same `page-1` or `page-2` alias in the previous
response, its HAR request, and the following response. Before the recorder
writes a candidate exchange, its catalog digest must match the corresponding
verified baseline digest. The metadata includes the Argus observation, which
records the expected candidate rejection with one validation time. The three
passing traversals include both the validation and final freshness times. A
failed clock check or interruption leaves the comparison unverified and
requires a new capture.

```sh
RV_STAGING_PROVIDER="$PERFENG_BASELINE" RV_STAGING_CANDIDATE="$PERFENG_CANDIDATE" \
  RV_STAGING_READER="$ARGUS_PILOT" RV_STAGING_SEED="$PERFENG_SEED" \
  python3 -B -m unittest discover -s scripts -p 'test_perf_staging_*.py' -v
```

## Replay all four staging pagination traversals

Keep both Perfeng providers stopped and wait until all four snapshots have
expired. Use the exact Argus executable pinned in the capture metadata and a
local Linux Docker daemon.

```sh
go run ./cmd/rv package-staging --comparison --capture evidence/staging-comparison \
  --out evidence/staging-comparison-bundle.json
sha256sum evidence/staging-comparison-bundle.json
go run ./cmd/rv replay-staging --bundle evidence/staging-comparison-bundle.json \
  --sha256 "$EXPECTED_BUNDLE_SHA256" --runner "$ARGUS_PILOT" \
  --out evidence/staging-comparison-replay.json
```

Set `EXPECTED_BUNDLE_SHA256` to the recorded comparison bundle digest.
The bundle binds each traversal's sanitized HAR, provider build, reader and
assertion revisions, validation times, and full live observation digest. Each
case imports into a fresh Microcks instance on its own internal Docker network.
The baseline serves the initial request and both recorded continuations. The
candidate serves the initial request and its one recorded continuation, and
its response still claims three pages. Both controls serve only the initial
request. The dispatcher rejects queries outside the case's exact request set.

For a runner that advertises pagination in its `--staging-replay-endpoint`
usage, the loopback relay admits only the next recorded request and forwards
only the exact Microcks body. The report records `requestOrderBasis: "http"`.
For the original Argus runner, replay selects `--staging-verify` and passes
the exact verified Microcks bodies in the recorded order. For multi-page
traversals this pinned runner requires the reader to consume every supplied
exchange in that order. The report records `requestOrderBasis: "closed-transport"`
for this earlier protocol.

Successful verification requires all four cases to agree with their live
observations and exact clocks, including Argus's rejection of the candidate
without returning a partial catalog. The report records each request's method,
path, query and response digest. Both multi-page simulations must reject an
unknown cursor. A case import or replay error leaves that case incomplete
while independent cases continue. The report retains the live finding
`newly exposed failure` whether replay verifies it or leaves it incomplete.

```sh
RV_STAGING_COMPARISON="$PWD/evidence/staging-comparison" RV_STAGING_READER="$ARGUS_PILOT" \
  go test -count=1 -v ./cmd/rv ./internal/replay -run '^TestStagingComparison'
```

Set `RV_STAGING_PROTOCOL=verified-microcks-body` when qualifying the original
four-capture matrix with its original runner.

## Reduce the staging pagination comparison

Keep both Perfeng providers stopped. Use a Linux host with local Docker and the
exact Argus executable pinned in the comparison. Reduction requires a runner
with multi-page HTTP replay and closed-transport verification. Supply one
duplicate baseline capture as a separate input. It must match the retained
baseline's sanitized HAR, traversal metadata and live observation.

```sh
cp -R evidence/staging-comparison/baseline evidence/staging-duplicate-baseline
go run ./cmd/rv reduce-staging --bundle evidence/staging-comparison-bundle.json \
  --sha256 "$EXPECTED_BUNDLE_SHA256" --runner "$ARGUS_PILOT" \
  --duplicate-baseline evidence/staging-duplicate-baseline \
  --out evidence/staging-reduction
```

Use a new evidence directory for each attempt. The command removes the extra
three-exchange copy and replays the seven retained exchanges through isolated
Microcks instances with Argus. The reduction is measured against the bundle
plus the duplicate capture, from ten exchanges to seven. The command publishes
the result directory atomically after writing the reports and artifacts. On
success, `accepted-bundle.json` has the exact bytes and digest of the original
four-traversal bundle.

The command also derives `baseline-resource-trial.json` by removing one item
from the first baseline page and leaving the original count, catalog digest
and page links intact. A verified rejection requires all three exact trial
responses to be served in order and the pinned reader to report an unverified
observation with exit code 1 and empty standard output. The same reader checks
the byte-verified baseline and trial again with `--staging-verify --staging-pages 3`
and a short parent deadline. This closed-transport control must reproduce the
full baseline observation and the trial rejection with the recorded clocks.
The trial artifact has its own digest and format. Use `accepted-bundle.json`
with `replay-staging` for subsequent verification.

Inspect `reduction.json` for the retained cases and resource counts, both bundle
and trial digests, the observed reader exit and the closed-transport outcomes.
`accepted-replay.json` records all four retained observations and the matched
HTTP responses. When a required replay or trial cannot be verified, the command
publishes an incomplete report and withholds the accepted bundle.

```sh
RV_STAGING_COMPARISON="$PWD/evidence/staging-comparison" \
  RV_STAGING_DUPLICATE_BASELINE="$PWD/evidence/staging-duplicate-baseline" \
  RV_STAGING_READER="$ARGUS_PILOT" \
  go test -count=1 -v ./cmd/rv -run '^TestReduceStaging'
```

## Review and approve a staging bundle

Generate the review from a completed reduction and its retained comparison
replay. Set `REDUCTION_DIR` to that evidence directory and `BUNDLE_SHA256` to
the recorded SHA-256 of `accepted-bundle.json`.

```sh
go run ./cmd/rv review-staging --bundle "$REDUCTION_DIR/accepted-bundle.json" \
  --sha256 "$BUNDLE_SHA256" --reduction "$REDUCTION_DIR/reduction.json" \
  --replay "$REDUCTION_DIR/accepted-replay.json" --out evidence/staging-review.json
jq . evidence/staging-review.json
```

The review shows the baseline and candidate side by side, including their
cursor chains, snapshot claims, sanitized capture digests and pinned build
identities. It includes the passing controls, the candidate rejection without
a partial catalog, the retained profile and approved baseline links, each
unknown-cursor rejection and both reduction trials. It contains summaries and
digests of the sanitized inputs. Inspect the proposed bundle SHA-256 and the
scope before signing the exact review file.

- The Perfeng owner confirms the synthetic staging scope and both Perfeng
  build identities.
- The Argus assertion owner approves the exact proposed bundle digest for
  shared replay with the listed reader and assertion revisions.

Each owner signs the same review bytes using their own OpenSSH Ed25519 key.
Run the following command separately as each owner with their key, then keep
the two detached signatures as `perfeng.sig` and `argus.sig`.

```sh
ssh-keygen -Y sign -f "$OWNER_KEY" -n release-verification-staging-review \
  evidence/staging-review.json
```

CI obtains the trusted signer keys independently of the approved artifacts.
The `--signers` file contains two different public keys, one plain
allowed-signers entry for `perfeng` and one for `argus-assertion-owner`.
Keep the review file byte-for-byte identical, including its final newline.
The replay report records both principals, key fingerprints, signature
digests and the review digest.

For a proposed revision, supply the original approved bundle, review and
signatures alongside the new reduction inputs:

```sh
go run ./cmd/rv review-staging --bundle "$REDUCTION_DIR/accepted-bundle.json" \
  --sha256 "$BUNDLE_SHA256" --reduction "$REDUCTION_DIR/reduction.json" \
  --replay "$REDUCTION_DIR/accepted-replay.json" --out evidence/staging-review.json \
  --accepted-bundle "$ACCEPTED_DIR/bundle.json" --accepted-review "$ACCEPTED_DIR/review.json" \
  --accepted-perfeng-signature "$ACCEPTED_DIR/perfeng.sig" \
  --accepted-argus-signature "$ACCEPTED_DIR/argus.sig" --signers "$TRUSTED_SIGNERS"
```

The revision review verifies the accepted signatures and identifies the
previous and proposed digests and the changed fields. A changed digest needs
both fresh signatures before shared replay.

To qualify the approved revision locally after expiry, keep both providers
stopped and run the pinned HTTP-capable Argus executable with local Docker:

```sh
go run ./cmd/rv replay-approved-staging --bundle "$REDUCTION_DIR/accepted-bundle.json" \
  --sha256 "$BUNDLE_SHA256" --review evidence/staging-review.json \
  --perfeng-signature evidence/perfeng.sig --argus-signature evidence/argus.sig \
  --signers "$TRUSTED_SIGNERS" --runner "$ARGUS_PILOT" --out evidence/staging-approved-replay.json
```

See [the consumer CI runbook](docs/consumer-staging.md) for the approved
artifact layout and offline workflow.
